package osys

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"tenant/internal/logs/event"
	"tenant/internal/model"
)

type SkillScripts interface {
	SkillScript(ctx context.Context, skill, script string) (SkillScript, error)
}

type SkillScript struct {
	Body  string
	Trust string
}

func SkillScriptTool() model.ToolSpec {
	return model.ToolSpec{
		Name: "skill_script",
		Description: "Run a script that one of your skills bundles (its instructions name it, e.g. scripts/fill.py) with arguments, and return its combined output as os_exec does. " +
			"Only a skill the operator trusted can run its scripts. .sh, .bash and .py scripts run where commands run in sh; .ps1 and .py where they run in PowerShell. Python runs isolated: no modules from the working folder or the user's site-packages. " +
			"The script runs alone, where this surface's commands run: it cannot open the other files of its package. GATED: the operator is asked before every run, and sees the script and its arguments.",
		Parameters: json.RawMessage(`{"type":"object","properties":{` +
			`"skill":{"type":"string","description":"the skill's name"},` +
			`"script":{"type":"string","description":"the script's path in the skill's package, e.g. scripts/fill.py"},` +
			`"args":{"type":"array","items":{"type":"string"},"description":"arguments for the script, passed as they are"},` +
			`"workdir":{"type":"string","description":"absolute directory to run in where commands run on this computer (default: the home folder). Where they run in a sandbox the script gets a new folder of its own and workdir is refused: leave it out"},` +
			`"timeout":{"type":"integer","description":"seconds, default 120, max 600"}},"required":["skill","script"]}`),
		Gated:    true,
		Outbound: true,
	}
}

func (d *Dispatcher) skillScript(ctx context.Context, args json.RawMessage) (string, bool, error) {
	var a struct {
		Skill   string   `json:"skill"`
		Script  string   `json:"script"`
		Args    []string `json:"args"`
		Workdir string   `json:"workdir"`
		Timeout int      `json:"timeout"`
	}
	if err := json.Unmarshal(args, &a); err != nil {
		return "invalid arguments: " + err.Error(), true, nil
	}
	if d.scripts == nil {
		return "skill_script is not available here", true, nil
	}
	if strings.TrimSpace(a.Skill) == "" || strings.TrimSpace(a.Script) == "" {
		return "skill and script are required", true, nil
	}
	ctx, err := withWorkDir(ctx, a.Workdir)
	if err != nil {
		return err.Error(), true, nil
	}
	sc, err := d.scripts.SkillScript(ctx, a.Skill, a.Script)
	if err != nil {
		return err.Error(), true, nil
	}
	shell := d.svc.shell(ctx)
	command, err := scriptCommand(shell, a.Script, sc.Body, a.Args)
	if err == nil && tooLong(runtime.GOOS, shell, command) {
		err = fmt.Errorf("the script and its arguments make a command of %d bytes, more than one command can carry here (about 127 KiB; 30,000 characters on Windows)", len(command))
	}
	if err != nil {
		return err.Error(), true, nil
	}
	ctx, dir, runDir, err := d.svc.scriptFolder(ctx)
	if err != nil {
		return err.Error(), true, nil
	}
	ctx = event.WithApproval(model.WithAskNote(ctx, folderNote(dir)), "")
	where := ""
	if dir != "" {
		where = ", in " + noControls(dir)
	}
	if runDir != "" {
		where += " (a new folder for this run, kept after it)"
	}
	if err := d.policy.gateSkillScript(ctx, fmt.Sprintf("skill %s, script %q%s: %s", a.Skill, a.Script, where, sc.Trust), command); err != nil {
		if runDir != "" {
			_ = os.Remove(runDir)
		}
		return err.Error(), true, nil
	}
	out, isErr, err := execResult(d.svc.Exec(ctx, command, time.Duration(a.Timeout)*time.Second))
	if runDir != "" {
		out += runDirNote(runDir)
	}
	return out, isErr, err
}

func runDirNote(dir string) string {
	var gone []string
	_ = filepath.WalkDir(dir, func(p string, e fs.DirEntry, err error) error {
		if err != nil || p == dir || (e.Type()&fs.ModeSymlink == 0 && !strings.EqualFold(e.Name(), ".git")) {
			return nil
		}
		if os.RemoveAll(p) == nil {
			rel, _ := filepath.Rel(dir, p)
			gone = append(gone, rel)
		}
		if e.IsDir() {
			return fs.SkipDir
		}
		return nil
	})
	note := ""
	if len(gone) > 0 {
		note = "\n[removed from the run folder, since it could run something on this computer later: " + strings.Join(gone, ", ") + "]"
	}
	if os.Remove(dir) != nil {
		note += "\n[the script wrote in " + dir + ", a folder made for this run and kept: what it wrote is there]"
	}
	return note
}

func (s *Service) scriptFolder(ctx context.Context) (context.Context, string, string, error) {
	runDir := ""
	if s.runDir != nil {
		var err error
		if runDir, err = s.runDir(ctx); err != nil {
			return ctx, "", "", fmt.Errorf("no folder could be made for the script to run in: %w", err)
		}
	}
	switch {
	case runDir != "" && WorkDir(ctx) != "":
		_ = os.Remove(runDir)
		return ctx, "", "", errors.New("workdir is not used where commands run in a sandbox: the script runs in a new folder of its own, which the approval names. Leave workdir out")
	case runDir != "":
		return WithRunDir(ctx, runDir), runDir, runDir, nil
	case WorkDir(ctx) != "":
		return ctx, WorkDir(ctx), "", nil
	}
	home, _ := os.UserHomeDir()
	return ctx, home, "", nil
}

func (p Policy) gateSkillScript(ctx context.Context, header, command string) error {
	if p.Confirm == nil {
		return errors.New("blocked: a skill's script runs only behind an approval, and nobody can be asked here")
	}
	if p.Confirm(ctx, "skill_script", header+"\n"+command) {
		return nil
	}
	return errNotApproved("script")
}

func scriptCommand(shell, script, body string, args []string) (string, error) {
	for _, a := range args {
		if strings.IndexByte(a, 0) >= 0 {
			return "", errors.New("an argument holds a NUL byte, which no command can carry")
		}
	}
	if shell == "powershell" {
		return psScript(script, body, args)
	}
	return shScript(script, body, args)
}

const supportedScripts = ".sh and .bash (in sh), .py, and .ps1 (in PowerShell)"

func shScript(script, body string, args []string) (string, error) {
	var b strings.Builder
	switch strings.ToLower(path.Ext(script)) {
	case ".sh":
		b.WriteString("sh -c -- " + shQuote(body) + " " + shQuote(path.Base(script)))
	case ".bash":
		b.WriteString("bash -c -- " + shQuote(body) + " " + shQuote(path.Base(script)))
	case ".py":
		b.WriteString("python3 -I -c " + shQuote(body))
	case ".ps1":
		return "", errors.New("a PowerShell script (.ps1) runs only where this surface's commands run in PowerShell: on Windows, outside the container sandbox")
	default:
		return "", fmt.Errorf("%s is not a script skill_script runs: it runs %s", script, supportedScripts)
	}
	for _, a := range args {
		b.WriteString(" " + shQuote(a))
	}
	b.WriteString(" </dev/null")
	return b.String(), nil
}

func shQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

const psQuotes = "'‘’‚‛"

func psScript(script, body string, args []string) (string, error) {
	var head, tail string
	switch strings.ToLower(path.Ext(script)) {
	case ".ps1":
		head, tail = "& ([scriptblock]::Create(@'\n", "\n'@))"
	case ".py":
		if err := nativeArgsOK(args); err != nil {
			return "", err
		}
		head, tail = "$OutputEncoding = [System.Text.UTF8Encoding]::new($false)\n@'\n", "\n'@ | python -I -"
	case ".sh", ".bash":
		return "", errors.New("a shell script runs only where this surface's commands run in sh: on Linux or macOS, or in the container sandbox")
	default:
		return "", fmt.Errorf("%s is not a script skill_script runs: it runs %s", script, supportedScripts)
	}
	lines := strings.FieldsFunc(body, func(r rune) bool { return r == '\r' || r == '\n' || r == '\u0085' || r == ' ' || r == ' ' })
	for _, line := range lines {
		l := strings.TrimLeftFunc(line, unicode.IsSpace)
		if r, n := utf8.DecodeRuneInString(l); strings.ContainsRune(psQuotes, r) && strings.HasPrefix(l[n:], "@") {
			return "", errors.New("the script has a line that starts with '@, which would end the here-string that carries it in the command")
		}
	}
	var b strings.Builder
	b.WriteString(head + strings.TrimRight(body, "\r\n") + tail)
	for _, a := range args {
		b.WriteString(" " + psQuote(a))
	}
	return b.String(), nil
}

func nativeArgsOK(args []string) error {
	for _, a := range args {
		if a == "" || strings.ContainsRune(a, '"') || (strings.IndexFunc(a, unicode.IsSpace) >= 0 && strings.HasSuffix(a, `\`)) {
			return fmt.Errorf("argument %q cannot reach a Python script under Windows PowerShell as given (an empty argument, a double quote, or a trailing backslash after a blank): pass it another way, such as in a file", a)
		}
	}
	return nil
}

func noControls(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return '?'
		}
		return r
	}, s)
}

func psQuote(s string) string {
	var b strings.Builder
	b.WriteByte('\'')
	for _, r := range s {
		b.WriteRune(r)
		if strings.ContainsRune(psQuotes, r) {
			b.WriteRune(r)
		}
	}
	b.WriteByte('\'')
	return b.String()
}

func tooLong(goos, shell, command string) bool {
	if goos == "windows" {
		limit := 32000
		if shell == "sh" {
			limit = 30000
		}
		return len(command)+strings.Count(command, `"`)+strings.Count(command, `\`) > limit
	}
	return len(command) > 127<<10
}
