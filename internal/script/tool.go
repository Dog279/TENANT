package script

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"tenant/internal/model"
)

const (
	ToolName      = "tool_script"
	Gate          = "script_tools"
	LanguageError = "The script is not valid Starlark: "
	ErrorMark     = "The script failed: "
	maxCode       = 256 << 10
)

const description = "Run a Starlark script: a small language that reads like Python. Use it to make several tool calls in one step and work on their results; only what the script prints comes back to you. Read large files and large results inside the script: what a direct call returns stays in your context, what a script reads does not.\n\n" +
	"Starlark is not Python: there is no import, no try/except, no class, no f-string (use \"%s\" % x or \"{}\".format(x)), no width or precision in % or format() (\"%.2f\" % x, \"%05d\" % n and \"{:.2f}\".format(x) fail: round with math.round(x * 100) / 100, pad with (\"00\" + str(n))[-2:]), no sum(), map() or filter() (write a loop or a comprehension), no open() or other file access, and no network. " +
	"It has while loops, recursion, sets, the json module (json.decode, json.encode, json.indent) and the math module. " +
	"Any tool you can call directly is called by its name with named arguments, as text = os_read_file(path=\"/tmp/a.txt\"), or as call(\"name\", key=value). " +
	"A tool that needs approval asks as usual; a denied or failed call stops the script with its error, and calls that already ran are not undone. " +
	"Results are text (json.decode(text) when it holds JSON). " +
	"At most 50 tool calls in one of your steps, across all its scripts; a script runs for at most 2 minutes of its own time and may allocate at most 1 GB in total: memory is not freed while it runs, so a script that builds many large values in a loop reaches the limit even if it keeps little."

type Dispatcher struct {
	Exe   string
	Arg   string
	Limit time.Duration
}

func Spec() model.ToolSpec {
	return model.ToolSpec{
		Name:        ToolName,
		Description: description,
		Parameters:  json.RawMessage(`{"type":"object","properties":{"code":{"type":"string","description":"The Starlark source to run."}},"required":["code"]}`),
		Gate:        Gate,
	}
}

func (Dispatcher) Tools() []model.ToolSpec { return []model.ToolSpec{Spec()} }

func (d Dispatcher) Dispatch(ctx context.Context, call model.ToolCall) (string, bool, error) {
	if call.Name != ToolName {
		return fmt.Sprintf("unknown tool %q", call.Name), true, nil
	}
	var a struct {
		Code string `json:"code"`
	}
	if err := json.Unmarshal(call.Arguments, &a); err != nil || strings.TrimSpace(a.Code) == "" {
		return "tool_script needs code: the Starlark source to run", true, nil
	}
	if len(a.Code) > maxCode {
		return fmt.Sprintf("the script is %d bytes; tool_script takes at most %d", len(a.Code), maxCode), true, nil
	}
	caller, tools := model.OpenScriptCalls(ctx)
	if caller == nil {
		return "tool_script is off: script_tools is not on for this model", true, nil
	}
	r, err := d.runner()
	if err != nil {
		return err.Error(), true, nil
	}
	f, err := r.run(ctx, a.Code, tools, caller)
	if err != nil {
		return withRan(err.Error(), f.ran), true, nil
	}
	text, failed := f.text()
	return text, failed, nil
}

func (d Dispatcher) runner() (runner, error) {
	r := runner{exe: d.Exe, arg: d.Arg, limit: d.Limit}
	if r.exe == "" {
		exe, err := executable()
		if err != nil {
			return r, err
		}
		r.exe = exe
	}
	if r.arg == "" {
		r.arg = RunnerArg
	}
	if r.limit <= 0 {
		r.limit = timeLimit
	}
	return r, nil
}

func withRan(text, ran string) string {
	if ran == "" {
		return text
	}
	return text + "\n" + ran
}

func (f final) text() (string, bool) {
	switch {
	case f.Kind == KindLanguage:
		return LanguageError + f.Error, true
	case f.Error != "" && f.Output != "":
		return withRan(f.Output+"\n\n"+ErrorMark+f.Error, f.ran), true
	case f.Error != "":
		return withRan(ErrorMark+f.Error, f.ran), true
	case f.Output == "":
		return "(the script printed nothing: only what it prints comes back)", false
	}
	return f.Output, false
}

func ErrorPart(result string, max int) string {
	if i := strings.LastIndex(result, "\n\n"+ErrorMark); i >= 0 {
		result = result[i+2:]
	}
	if r := []rune(result); len(r) > max {
		return string(r[:max])
	}
	return result
}
