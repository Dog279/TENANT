# Tenant's code runner (TEN-584): a Python that keeps its variables between
# calls. Tenant starts it where the surface's commands run (in the sandbox when
# there is one) and speaks to it over its standard input and output: one JSON
# request per line in, one marked JSON answer per line out. What the code
# prints, and what any process it starts prints, goes to capture files, never
# to the answers' stream, so nothing the code does can forge an answer.
#
# When Tenant turns script tool calls on for a request (TEN-689, a trial, off by
# default), the code can `import tenant` and call tenant.call(name, **args): the
# runner writes a marked call line on the answers' stream and reads Tenant's
# reply line from its requests' stream. Tenant runs the call through the same
# gate a model's call goes through and decides everything; this side only asks.
import ast, json, os, sys, tempfile, threading, traceback, types

MARK = "\x1eTENANT-PY "
LIMIT = 64 * 1024  # characters of each of stdout, stderr, value and error

def clip(text):
    if text is None or len(text) <= LIMIT:
        return text
    half = LIMIT // 2
    return text[:half] + "\n[... %d characters cut ...]\n" % (len(text) - LIMIT) + text[-half:]

def drain(f):
    f.flush()
    f.seek(0)
    data = f.read().decode("utf-8", "replace").replace("\r\n", "\n")  # Windows writes \r\n
    f.close()
    return clip(data)

class ToolError(Exception):
    """A tool call from the code that Tenant refused, or that failed."""

def tenant_module(answers, requests, state, lock):
    def call(name, **args):
        with lock:
            # Checked under the lock: once a cell has answered, a thread it left
            # running must not read the next request as its reply.
            if not state["on"]:
                raise RuntimeError("tenant.call is off: the trial is off, or the cell that started this thread has answered")
            # allow_nan=False: NaN or Infinity is not JSON, and Tenant would
            # drop the line, leaving the call waiting until the time limit.
            line = json.dumps({"id": state["id"], "call": {"n": state["n"] + 1, "name": name, "args": args}}, allow_nan=False)
            state["n"] += 1
            n = state["n"]
            answers.write(MARK + line + "\n")
            line = requests.readline()
        if not line:
            raise RuntimeError("Tenant closed the runner")
        reply = json.loads(line)
        if reply.get("reply") != n:
            raise RuntimeError("tenant.call got a reply out of turn")
        result = reply.get("result") or ""
        if reply.get("failed"):
            raise ToolError(result)
        try:
            return json.loads(result)
        except ValueError:
            return result

    mod = types.ModuleType("tenant")
    mod.call, mod.ToolError = call, ToolError
    return mod

def main():
    answers = os.fdopen(os.dup(1), "w", encoding="utf-8", buffering=1)
    requests = os.fdopen(os.dup(0), "r", encoding="utf-8")
    null = os.open(os.devnull, os.O_RDONLY)  # input() reads nothing, never a request
    os.dup2(null, 0)
    os.close(null)
    env = {"__name__": "__main__", "__builtins__": __builtins__}
    state = {"on": False, "id": None, "n": 0}
    lock = threading.Lock()
    tenant = tenant_module(answers, requests, state, lock)
    answers.write(MARK + json.dumps({"ready": True, "python": sys.version.split()[0]}) + "\n")
    for line in requests:
        try:
            req = json.loads(line)
        except ValueError:
            continue
        with lock:
            state.update(on=req.get("calls") is True, id=req.get("id"), n=0)
        if state["on"]:
            sys.modules["tenant"] = tenant
        else:
            sys.modules.pop("tenant", None)
        out, err = tempfile.TemporaryFile(), tempfile.TemporaryFile()
        sys.stdout.flush()
        sys.stderr.flush()
        os.dup2(out.fileno(), 1)
        os.dup2(err.fileno(), 2)
        value = error = None
        try:
            tree = ast.parse(req.get("code", ""), "<cell>", "exec")
            last = None
            if tree.body and isinstance(tree.body[-1], ast.Expr):
                last = ast.Expression(tree.body.pop().value)
            exec(compile(tree, "<cell>", "exec"), env)
            if last is not None:
                result = eval(compile(last, "<cell>", "eval"), env)
                if result is not None:
                    value = repr(result)
        except SystemExit as e:
            error = "SystemExit(%r): the runner keeps running, and keeps its variables" % (e.code,)
        except BaseException:
            kind, exc, tb = sys.exc_info()
            error = "".join(traceback.format_exception(kind, exc, tb.tb_next))
        try:
            sys.stdout.flush()
            sys.stderr.flush()
        except Exception:
            pass
        with lock:
            state["on"] = False
            answers.write(MARK + json.dumps({"id": req.get("id"), "stdout": drain(out), "stderr": drain(err),
                                             "value": clip(value), "error": clip(error)}) + "\n")

main()
