package osys

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"
	"unicode"

	"tenant/internal/logs/event"
	"tenant/internal/model"
)

type Policy struct {
	AllowExec  bool
	AllowWrite bool
	Confirm    func(ctx context.Context, action, detail string) bool
	Roots      Roots
	OnSecret   func(ctx context.Context, r SecretRefusal)
	OnProcess  func(ctx context.Context, asked string, r *ForeignProcess)
	Before     func(ctx context.Context, command string) error
}

type SecretRefusal struct {
	Tool   string
	Target string
	Entry  string
	Asked  string
}

const secretRecorded = ". Each refusal is recorded in the Security log, and a second one for the same file alerts the operator"

func (p Policy) gateWrite(ctx context.Context, action, detail string) error {
	if p.AllowWrite {
		return nil
	}
	if p.Confirm == nil {
		return fmt.Errorf("blocked: writing files is disabled — enable it (--os-allow-write)")
	}
	if p.Confirm(ctx, action, detail) {
		return nil
	}
	return errNotApproved("write")
}

func errNotApproved(what string) error {
	return fmt.Errorf("blocked: this %s wasn't approved (denied, timed out, or refused by a safety setting). "+
		"This is a safety boundary, not a bug", what)
}

func (p Policy) gateExec(ctx context.Context, command string) error {
	if p.Before != nil {
		if err := p.Before(ctx, command); err != nil {
			return err
		}
	}
	dangerous, reason := Classify(command)
	action, detail := "os_exec", command
	if dangerous {
		action, detail = "os_exec_dangerous", command+"  [DANGER: "+strings.Join(strings.Fields(reason), " ")+"]"
	}
	if p.AllowExec && !dangerous {
		return nil
	}
	if p.Confirm != nil && p.Confirm(ctx, action, detail) {
		return nil
	}
	if dangerous {
		return fmt.Errorf("blocked: this command looks destructive (%s) and was not approved. "+
			"This is a safety boundary, not a bug", reason)
	}
	if p.Confirm != nil {
		return errNotApproved("command")
	}
	return fmt.Errorf("blocked: command execution is disabled — enable it (--os-allow-exec). " +
		"Running shell commands is the highest-risk capability; off by default")
}

var (
	nestedPS = regexp.MustCompile("(?is)^\\s*powershell(?:\\.exe)?(?:\\s+-(?:NoProfile|NonInteractive|NoLogo|nop|noni|nol|(?:ExecutionPolicy|ep|ex)\\s+\\w+))*\\s+-c(?:ommand)?\\s+\"([^\"`]*\\$[^\"`]*)\"\\s*$")
	psDollar = regexp.MustCompile("(?is)\\b(?:powershell|pwsh)(?:\\.exe)?\\s[^|;&\"]*-c(?:ommand)?\\s+\"[^\"`]*\\$")
)

func unnestPowerShell(command string) (run, note string) {
	if m := nestedPS.FindStringSubmatch(command); m != nil {
		return m[1], "\n[note: this already runs in PowerShell, so the script inside your powershell -Command \"...\" was run directly: wrapped, the outer shell expands its $variables to nothing first. Send the script by itself.]"
	}
	if psDollar.MatchString(command) {
		return command, "\n[note: this already runs in PowerShell. Inside a nested powershell -Command \"...\" the outer shell expands every $variable (to nothing) before the inner one starts. Send the script by itself, or single-quote it.]"
	}
	return command, ""
}

type Dispatcher struct {
	svc     *Service
	policy  Policy
	scripts SkillScripts
}

func NewDispatcher(svc *Service, policy Policy) *Dispatcher {
	return &Dispatcher{svc: svc, policy: policy}
}

func (d *Dispatcher) WithSkillScripts(s SkillScripts) *Dispatcher {
	d.scripts = s
	return d
}

func (d *Dispatcher) refusal(ctx context.Context, tool, asked string, err error) string {
	var far *ForeignProcess
	if errors.As(err, &far) && d.policy.OnProcess != nil {
		d.policy.OnProcess(ctx, tool+" "+asked, far)
	}
	var s *SecretError
	if !errors.As(err, &s) || d.policy.OnSecret == nil {
		return err.Error()
	}
	d.policy.OnSecret(ctx, SecretRefusal{Tool: tool, Target: s.Target, Entry: s.Entry, Asked: asked})
	return err.Error() + secretRecorded
}

func (d *Dispatcher) named(ctx context.Context, tool, by, text, asked string) (string, bool) {
	err := d.policy.Roots.Named(text, WorkDir(ctx), by)
	if err == nil {
		return "", false
	}
	return d.refusal(ctx, tool, asked, err), true
}

func (d *Dispatcher) Tools() []model.ToolSpec {
	obj := func(props string, req ...string) json.RawMessage {
		r := ""
		for i, x := range req {
			if i > 0 {
				r += ","
			}
			r += `"` + x + `"`
		}
		return json.RawMessage(`{"type":"object","properties":{` + props + `},"required":[` + r + `]}`)
	}
	tools := []model.ToolSpec{
		{Name: "os_sysinfo", Description: "Report this machine's OS, arch, hostname, CPU count, user, home and working directory.",
			Parameters: obj(``)},
		{Name: "os_read_file", Description: "Read a text file from this machine by absolute or relative path: lines from offset (1-based) for limit lines, default the whole file up to one page (~100K chars). A cut read ends with next_offset; read again from there for the rest.",
			Parameters: obj(`"path":{"type":"string"},"offset":{"type":"integer","description":"first line to read, 1-based (default 1)"},"limit":{"type":"integer","description":"how many lines (default: to the end of the page)"}`, "path"), ResultLabels: []model.InfoFlowLabel{{Sensitivity: model.SensitivitySensitive, Provenance: model.ProvenanceLocalFile}}},
		{Name: "os_read_image", Description: "Inspect an image file (png/jpeg/gif/webp): reports format and pixel dimensions. The image itself is shown to models that can see images.",
			Parameters: obj(`"path":{"type":"string"}`, "path"), ResultLabels: []model.InfoFlowLabel{{Sensitivity: model.SensitivitySensitive, Provenance: model.ProvenanceLocalFile}}},
		{Name: "os_list_dir", Description: "List a directory's entries (type, size, name). Defaults to the current directory.",
			Parameters: obj(`"path":{"type":"string","description":"directory path (default '.')"}`)},
		{Name: "os_processes", Description: "List running processes on this machine.",
			Parameters: obj(``)},
		{Name: "os_write_file", Description: "Create or overwrite a text file with the given content (markdown, code, JSON, etc.). Missing parent folders are created. GATED: needs write permission or approval.",
			Parameters: obj(`"path":{"type":"string"},"content":{"type":"string"},"create_dirs":{"type":"boolean","description":"create missing parent folders (default true)"}`, "path", "content"), Gated: true},
		{Name: "os_append_file", Description: "Append text to a file, creating it (and parent folders) if absent. GATED: needs write permission or approval.",
			Parameters: obj(`"path":{"type":"string"},"content":{"type":"string"}`, "path", "content"), Gated: true},
		{Name: "os_edit_file", Description: "Edit an existing text file by replacing old_string with new_string. old_string must be unique unless replace_all is set. GATED: needs write permission or approval.",
			Parameters: obj(`"path":{"type":"string"},"old_string":{"type":"string"},"new_string":{"type":"string"},"replace_all":{"type":"boolean"}`, "path", "old_string", "new_string"), Gated: true},
		{Name: "os_make_dir", Description: "Create a directory (and any missing parents). GATED: needs write permission or approval.",
			Parameters: obj(`"path":{"type":"string"}`, "path"), Gated: true},
		{Name: "os_exec", Description: "Run a shell command on this machine (PowerShell on Windows, sh on Linux/macOS) and return its combined stdout+stderr; long output keeps its start and end. The command is the script itself: don't wrap it in powershell -Command or sh -c. GATED: off unless enabled; destructive commands need explicit approval. " +
			"Use for builds, installs, git, package managers, processes and scripts. To read or change files prefer os_read_file / os_edit_file / os_write_file over cat, sed or heredocs. " +
			"There is no terminal: nothing can answer a prompt, so pass non-interactive flags (-y, --yes, --non-interactive, CI=1). sudo can't ask for a password; if a command needs it, ask the operator to run it. " +
			"A command still running at its timeout is moved to the background (see os_process), or ended where commands run in a sandbox; background: true starts it there at once (servers, watchers, long builds)." + rsyncNote(runtime.GOOS),
			Parameters: obj(`"command":{"type":"string"},"workdir":{"type":"string","description":"absolute directory to run in (default: the home folder)"},"timeout":{"type":"integer","description":"seconds, default 120, max 600"},"background":{"type":"boolean","description":"return at once with a process id instead of waiting"}`, "command"), Gated: true, Outbound: true},
		{Name: "os_python", Description: "Run Python code in a runner that keeps its variables, imports and functions between calls (one runner per conversation). " +
			"It runs where this surface's commands run: in its sandbox when it has one, else on this machine. " +
			"Returns what the code printed, the value of a last expression, or the traceback. There is no input: input() reads nothing. " +
			"A call still running at its timeout ends the runner and its variables; reset: true starts a fresh one. GATED: running code is running a command, so it needs exec permission or approval.",
			Parameters: obj(`"code":{"type":"string"},"timeout":{"type":"integer","description":"seconds, default 60, max 600"},"reset":{"type":"boolean","description":"start a fresh runner first, without the variables of earlier calls"}`, "code"), Gated: true, Outbound: true},
		{Name: "os_process", Description: "The commands os_exec left running in the background: list; log (lines from offset for limit lines, default the last 200); wait (until it exits, up to timeout seconds, default 30); kill; write (one line to its stdin, for a y/n prompt). Logs page like os_read_file. GATED: kill and write need exec permission or approval.",
			Parameters: obj(`"action":{"type":"string","enum":["list","log","wait","kill","write"]},"id":{"type":"string","description":"the process id os_exec returned"},"offset":{"type":"integer"},"limit":{"type":"integer"},"timeout":{"type":"integer","description":"wait: seconds, default 30"},"input":{"type":"string","description":"write: the line to send"}`, "action"), Gated: true},
	}
	if d.scripts != nil {
		tools = append(tools, SkillScriptTool())
	}
	return tools
}

func rsyncNote(goos string) string {
	if goos != "darwin" {
		return ""
	}
	return " In the macOS sandbox rsync -a into Documents or another writable folder itself copies the files and then fails: use rsync -rlt, or copy into a subfolder."
}

func (d *Dispatcher) Dispatch(ctx context.Context, call model.ToolCall) (string, bool, error) {
	switch call.Name {
	case "os_sysinfo":
		return d.svc.SysInfo(), false, nil
	case "os_read_file":
		return d.readFile(ctx, call.Arguments)
	case "os_read_image":
		return d.readImage(ctx, call.Arguments)
	case "os_list_dir":
		return d.listDir(ctx, call.Arguments)
	case "os_processes":
		out, err := d.svc.Processes(ctx)
		if err != nil {
			return "os_processes failed: " + err.Error(), true, nil
		}
		return out, false, nil
	case "os_write_file":
		return d.writeFile(ctx, call.Arguments)
	case "os_append_file":
		return d.appendFile(ctx, call.Arguments)
	case "os_edit_file":
		return d.editFile(ctx, call.Arguments)
	case "os_make_dir":
		return d.makeDir(ctx, call.Arguments)
	case "os_exec":
		return d.exec(ctx, call.Arguments)
	case "os_process":
		return d.process(ctx, call.Arguments)
	case "os_python":
		return d.python(ctx, call.Arguments)
	case "skill_script":
		return d.skillScript(ctx, call.Arguments)
	default:
		return "unknown os tool: " + call.Name, true, nil
	}
}

func (d *Dispatcher) python(ctx context.Context, args json.RawMessage) (string, bool, error) {
	var a struct {
		Code    string `json:"code"`
		Timeout int    `json:"timeout"`
		Reset   bool   `json:"reset"`
	}
	if err := json.Unmarshal(args, &a); err != nil {
		return "invalid arguments: " + err.Error(), true, nil
	}
	if strings.TrimSpace(a.Code) == "" {
		return "code is required", true, nil
	}
	if out, refused := d.named(ctx, "os_python", "this code names it", a.Code, a.Code); refused {
		return out, true, nil
	}
	if d.svc.pyStart == nil {
		return "os_python is not available here: this machine runs commands with os_exec only", true, nil
	}
	ctx = event.WithApproval(model.WithAskNote(ctx, pythonNote(a.Reset)), "")
	if err := d.policy.gatePython(ctx, a.Code); err != nil {
		return err.Error(), true, nil
	}
	out, err := d.svc.RunPython(ctx, a.Code, time.Duration(a.Timeout)*time.Second, a.Reset)
	switch {
	case errors.Is(err, errPythonRaised):
		return out, true, nil
	case err != nil:
		return strings.TrimSpace(out + "\n" + err.Error()), true, nil
	}
	return out, false, nil
}

func pythonNote(reset bool) string {
	if reset {
		return "Runs as Python code in a fresh runner"
	}
	return "Runs as Python code in this conversation's runner, in whatever folder and with whatever variables earlier calls left"
}

func (p Policy) gatePython(ctx context.Context, code string) error {
	if p.AllowExec {
		return nil
	}
	if p.Confirm != nil && p.Confirm(ctx, "os_python", code) {
		return nil
	}
	if p.Confirm != nil {
		return errNotApproved("code")
	}
	return fmt.Errorf("blocked: running code is command execution, which is disabled — enable it (--os-allow-exec)")
}

func (d *Dispatcher) readFile(ctx context.Context, args json.RawMessage) (string, bool, error) {
	var a struct {
		Path   string `json:"path"`
		Offset int    `json:"offset"`
		Limit  int    `json:"limit"`
	}
	if err := json.Unmarshal(args, &a); err != nil {
		return "invalid arguments: " + err.Error(), true, nil
	}
	if strings.TrimSpace(a.Path) == "" {
		return "path is required", true, nil
	}
	target, err := d.policy.Roots.Resolve(a.Path, false)
	if err != nil {
		return d.refusal(ctx, "os_read_file", a.Path, err), true, nil
	}
	if err := d.svc.mayReadLog(ctx, target); err != nil {
		return d.refusal(ctx, "os_read_file", a.Path, err), true, nil
	}
	out, err := d.svc.ReadFile(target, a.Offset, a.Limit, !plainPages(ctx), d.policy.Roots.CheckOpenedRead)
	if err != nil {
		return d.refusal(ctx, "os_read_file", a.Path, err), true, nil
	}
	return out, false, nil
}

func (d *Dispatcher) readImage(ctx context.Context, args json.RawMessage) (string, bool, error) {
	var a struct {
		Path string `json:"path"`
	}
	if err := json.Unmarshal(args, &a); err != nil {
		return "invalid arguments: " + err.Error(), true, nil
	}
	if strings.TrimSpace(a.Path) == "" {
		return "path is required", true, nil
	}
	target, err := d.policy.Roots.Resolve(a.Path, false)
	if err != nil {
		return d.refusal(ctx, "os_read_image", a.Path, err), true, nil
	}
	if err := d.svc.mayReadLog(ctx, target); err != nil {
		return d.refusal(ctx, "os_read_image", a.Path, err), true, nil
	}
	out, data, err := d.svc.ReadImageBytes(target, d.policy.Roots.CheckOpenedRead)
	if err == nil {
		model.AttachImage(ctx, data, filepath.Base(target))
	}
	if err != nil {
		return d.refusal(ctx, "os_read_image", a.Path, err), true, nil
	}
	return out, false, nil
}

func (d *Dispatcher) writeFile(ctx context.Context, args json.RawMessage) (string, bool, error) {
	var a struct {
		Path       string `json:"path"`
		Content    string `json:"content"`
		CreateDirs *bool  `json:"create_dirs"`
	}
	if err := json.Unmarshal(args, &a); err != nil {
		return "invalid arguments: " + err.Error(), true, nil
	}
	if strings.TrimSpace(a.Path) == "" {
		return "path is required", true, nil
	}
	ctx = model.WithAskNote(ctx, fmt.Sprintf("Content: %d bytes.", len(a.Content)))
	target, err := d.resolveWrite(ctx, a.Path)
	if err != nil {
		return d.refusal(ctx, "os_write_file", a.Path, err), true, nil
	}
	detail := "write " + a.Path
	if d.svc.Exists(target) {
		detail = "OVERWRITE existing file " + a.Path
	}
	if err := d.policy.gateWrite(ctx, "os_write", detail); err != nil {
		return err.Error(), true, nil
	}
	createDirs := true
	if a.CreateDirs != nil {
		createDirs = *a.CreateDirs
	}
	out, err := d.svc.WriteFile(target, a.Content, createDirs, d.policy.Roots.CheckOpenedWrite)
	if err != nil {
		return d.refusal(ctx, "os_write_file", a.Path, err), true, nil
	}
	return out, false, nil
}

func (d *Dispatcher) appendFile(ctx context.Context, args json.RawMessage) (string, bool, error) {
	var a struct {
		Path    string `json:"path"`
		Content string `json:"content"`
	}
	if err := json.Unmarshal(args, &a); err != nil {
		return "invalid arguments: " + err.Error(), true, nil
	}
	if strings.TrimSpace(a.Path) == "" {
		return "path is required", true, nil
	}
	ctx = model.WithAskNote(ctx, fmt.Sprintf("Content: %d bytes.", len(a.Content)))
	target, err := d.resolveWrite(ctx, a.Path)
	if err != nil {
		return d.refusal(ctx, "os_append_file", a.Path, err), true, nil
	}
	if err := d.policy.gateWrite(ctx, "os_append", "append to "+a.Path); err != nil {
		return err.Error(), true, nil
	}
	out, err := d.svc.AppendFile(target, a.Content, d.policy.Roots.CheckOpenedWrite)
	if err != nil {
		return d.refusal(ctx, "os_append_file", a.Path, err), true, nil
	}
	return out, false, nil
}

func (d *Dispatcher) editFile(ctx context.Context, args json.RawMessage) (string, bool, error) {
	var a struct {
		Path       string `json:"path"`
		OldString  string `json:"old_string"`
		NewString  string `json:"new_string"`
		ReplaceAll bool   `json:"replace_all"`
	}
	if err := json.Unmarshal(args, &a); err != nil {
		return "invalid arguments: " + err.Error(), true, nil
	}
	if strings.TrimSpace(a.Path) == "" {
		return "path is required", true, nil
	}
	everywhere := ""
	if a.ReplaceAll {
		everywhere = ", everywhere it occurs"
	}
	ctx = model.WithAskNote(ctx, fmt.Sprintf("Replaces %d bytes of text with %d%s.", len(a.OldString), len(a.NewString), everywhere))
	target, err := d.resolveWrite(ctx, a.Path)
	if err != nil {
		return d.refusal(ctx, "os_edit_file", a.Path, err), true, nil
	}
	if err := d.policy.gateWrite(ctx, "os_edit", "edit "+a.Path); err != nil {
		return err.Error(), true, nil
	}
	out, err := d.svc.EditFile(target, a.OldString, a.NewString, a.ReplaceAll, d.policy.Roots.CheckOpenedWrite)
	if err != nil {
		return d.refusal(ctx, "os_edit_file", a.Path, err), true, nil
	}
	return out, false, nil
}

func (d *Dispatcher) makeDir(ctx context.Context, args json.RawMessage) (string, bool, error) {
	var a struct {
		Path string `json:"path"`
	}
	if err := json.Unmarshal(args, &a); err != nil {
		return "invalid arguments: " + err.Error(), true, nil
	}
	if strings.TrimSpace(a.Path) == "" {
		return "path is required", true, nil
	}
	target, err := d.resolveWrite(ctx, a.Path)
	if err != nil {
		return d.refusal(ctx, "os_make_dir", a.Path, err), true, nil
	}
	if err := d.policy.gateWrite(ctx, "os_mkdir", "create directory "+a.Path); err != nil {
		return err.Error(), true, nil
	}
	out, err := d.svc.MakeDir(target)
	if err != nil {
		return d.refusal(ctx, "os_make_dir", a.Path, err), true, nil
	}
	return out, false, nil
}

func (d *Dispatcher) listDir(ctx context.Context, args json.RawMessage) (string, bool, error) {
	var a struct {
		Path string `json:"path"`
	}
	if err := json.Unmarshal(args, &a); err != nil {
		return "invalid arguments: " + err.Error(), true, nil
	}
	target, err := d.policy.Roots.Resolve(a.Path, false)
	if err != nil {
		return d.refusal(ctx, "os_list_dir", a.Path, err), true, nil
	}
	out, err := d.svc.ListDir(target)
	if err != nil {
		return d.refusal(ctx, "os_list_dir", a.Path, err), true, nil
	}
	return out, false, nil
}

func (d *Dispatcher) resolveWrite(ctx context.Context, path string) (string, error) {
	target, err := d.policy.Roots.Resolve(path, true)
	var out *OutsideRootsError
	if !errors.As(err, &out) {
		return target, err
	}
	if d.policy.Confirm == nil || !d.policy.Confirm(ctx, "os_write_outside", "write "+out.Target+" (outside the writable roots: "+strings.Join(out.Roots, ", ")+")") {
		return "", err
	}
	return out.Target, nil
}

func (d *Dispatcher) exec(ctx context.Context, args json.RawMessage) (string, bool, error) {
	var a struct {
		Command    string `json:"command"`
		Workdir    string `json:"workdir"`
		Timeout    int    `json:"timeout"`
		Background bool   `json:"background"`
	}
	if err := json.Unmarshal(args, &a); err != nil {
		return "invalid arguments: " + err.Error(), true, nil
	}
	if strings.TrimSpace(a.Command) == "" {
		return "command is required", true, nil
	}
	ctx, err := withWorkDir(ctx, a.Workdir)
	if err != nil {
		return err.Error(), true, nil
	}
	note := ""
	if runtime.GOOS == "windows" {
		a.Command, note = unnestPowerShell(a.Command)
	}
	if out, refused := d.named(ctx, "os_exec", "this command names it", a.Command, a.Command); refused {
		return out, true, nil
	}
	ctx = event.WithApproval(ctx, "")
	if err := d.policy.gateExec(ctx, a.Command); err != nil {
		return err.Error(), true, nil
	}
	if a.Background {
		out, err := d.svc.Background(ctx, a.Command)
		if err != nil {
			return err.Error(), true, nil
		}
		return out + note, false, nil
	}
	out, err := d.svc.Exec(ctx, a.Command, time.Duration(a.Timeout)*time.Second)
	return execResult(out+note, err)
}

func execResult(out string, err error) (string, bool, error) {
	if err != nil {
		return fmt.Sprintf("%s\n[exit error: %v]", out, err), true, nil
	}
	if strings.TrimSpace(out) == "" {
		out = "(no output)"
	}
	return out, false, nil
}

func withWorkDir(ctx context.Context, workdir string) (context.Context, error) {
	if workdir == "" {
		return model.WithAskNote(ctx, FolderNote("")), nil
	}
	dir := workdir
	if dir == "~" || strings.HasPrefix(dir, "~/") {
		home, _ := os.UserHomeDir()
		dir = home + dir[1:]
	}
	if (len(dir) > 1 && strings.ContainsRune(`\/`, rune(dir[0])) && strings.ContainsRune(`\/`, rune(dir[1]))) || networkPath(dir) {
		return ctx, errors.New(`workdir must not be a network path (\\host\share): cd there inside the command instead, so that it is approved with the command`)
	}
	if !filepath.IsAbs(dir) {
		return ctx, errors.New("workdir must be an absolute path (or start with ~)")
	}
	dir = filepath.Clean(dir)
	return WithWorkDir(model.WithAskNote(ctx, FolderNote(dir)), dir), nil
}

const folderNoteMax = 200

func FolderNote(dir string) string {
	if dir == "" {
		return "In the default folder (none was given)"
	}
	shown := []rune(strings.NewReplacer("\n", "⏎", "\r", "⏎").Replace(dir))
	if n := len(shown); n > folderNoteMax {
		return "In the folder " + string(shown[:folderNoteMax/2]) + "…" + string(shown[n-folderNoteMax/2+1:])
	}
	return "In the folder " + string(shown)
}

const (
	processCommandMax = 60
	processInputMax   = 105
)

func (d *Dispatcher) withProcessNote(ctx context.Context, action, id, input string) context.Context {
	what := "a process that is not known here"
	if pr, err := d.svc.find(ctx, id); err == nil {
		head, tail, _ := quoteEnds(pr.Command, processCommandMax)
		if what = head; tail != "" {
			what += "…" + tail
		}
	}
	if action == "kill" {
		return model.WithAskNote(ctx, "Stops "+what)
	}
	kept := "Types " + inputSize(input) + " and Enter into " + what
	shown, tail, missing := quoteEnds(input, processInputMax)
	if tail != "" {
		shown += fmt.Sprintf(" … %d characters not shown … %s", missing, tail)
	}
	return model.WithAskNotes(ctx, kept+": "+shown, kept)
}

func inputSize(input string) string {
	size := fmt.Sprintf("%d bytes", len(input))
	if n := strings.Count(strings.NewReplacer("\r\n", "\n", "\r", "\n").Replace(input), "\n"); n > 0 {
		size += fmt.Sprintf(" in %d lines", n+1)
	}
	return size
}

func quoteEnds(s string, max int) (head, tail string, missing int) {
	r := []rune(s)
	from, to, room := 0, len(r), max*2/3
	for ; from < to; from++ {
		q := quoteRune(r[from])
		if len([]rune(q)) > room {
			break
		}
		head, room = head+q, room-len([]rune(q))
	}
	for room += max - max*2/3; from < to; to-- {
		q := quoteRune(r[to-1])
		if len([]rune(q)) > room {
			break
		}
		tail, room = q+tail, room-len([]rune(q))
	}
	if from == to {
		return `"` + head + tail + `"`, "", 0
	}
	return `"` + head + `"`, `"` + tail + `"`, to - from
}

func quoteRune(r rune) string {
	q := strconv.Quote(string(r))
	if unicode.In(r, unicode.Other_Default_Ignorable_Code_Point, unicode.Variation_Selector) {
		q = strconv.QuoteToASCII(string(r))
	}
	return q[1 : len(q)-1]
}

func (d *Dispatcher) process(ctx context.Context, args json.RawMessage) (string, bool, error) {
	var a struct {
		Action  string `json:"action"`
		ID      string `json:"id"`
		Offset  int    `json:"offset"`
		Limit   int    `json:"limit"`
		Timeout int    `json:"timeout"`
		Input   string `json:"input"`
	}
	if err := json.Unmarshal(args, &a); err != nil {
		return "invalid arguments: " + err.Error(), true, nil
	}
	if a.Action != "list" && strings.TrimSpace(a.ID) == "" {
		return "id is required", true, nil
	}
	asked := a.Action + " " + a.ID
	var far *ForeignProcess
	if _, err := d.svc.find(ctx, a.ID); a.Action != "list" && errors.As(err, &far) {
		return d.refusal(ctx, "os_process", asked, err), true, nil
	}
	var out string
	var err error
	switch a.Action {
	case "list":
		return d.svc.ProcessList(ctx), false, nil
	case "log":
		out, err = d.svc.ProcessLog(ctx, a.ID, a.Offset, a.Limit)
	case "wait":
		out, err = d.svc.ProcessWait(ctx, a.ID, time.Duration(a.Timeout)*time.Second)
	case "kill", "write":
		if a.Action == "write" {
			if out, refused := d.named(ctx, "os_process", "this input names it", a.Input, ""); refused {
				return out, true, nil
			}
		}
		if !d.policy.AllowExec {
			ctx = d.withProcessNote(ctx, a.Action, a.ID, a.Input)
			if d.policy.Confirm == nil || !d.policy.Confirm(ctx, "os_exec", "os_process "+asked) {
				return errNotApproved("command").Error(), true, nil
			}
		}
		if a.Action == "kill" {
			out, err = d.svc.ProcessKill(ctx, a.ID)
		} else {
			out, err = d.svc.ProcessWrite(ctx, a.ID, a.Input)
		}
	default:
		return "action must be list, log, wait, kill or write", true, nil
	}
	if err != nil {
		return d.refusal(ctx, "os_process", asked, err), true, nil
	}
	return out, false, nil
}
