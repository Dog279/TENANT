package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/mattn/go-isatty"

	"tenant/internal/logs"
	"tenant/internal/logs/catalog"
	"tenant/internal/logs/event"
	"tenant/internal/procprotect"
	"tenant/internal/version"
)

var ackConsole = func() (in *bufio.Reader, out io.Writer, interactive bool) {
	return bufio.NewReader(os.Stdin), os.Stderr, fileIsTerminal(os.Stdin) && fileIsTerminal(os.Stderr)
}

func fileIsTerminal(f *os.File) bool {
	return isatty.IsTerminal(f.Fd()) || isatty.IsCygwinTerminal(f.Fd())
}

var systemLog = writeSystemLog

var testBuildNote string

var afterProtect func(procprotect.Report)

var sessionHelperEnv []string

const protectionLinePrefix = "protection: "

const (
	maxProtectionLine   = 64 << 10
	maxReportedControls = 64
)

func reportedProtection(out []byte) (procprotect.Report, error) {
	for _, line := range strings.Split(string(out), "\n") {
		body, ok := strings.CutPrefix(strings.TrimSpace(line), protectionLinePrefix)
		if !ok {
			continue
		}
		var r procprotect.Report
		bad := func(why string) (procprotect.Report, error) {
			return procprotect.Report{}, errors.New("the new binary's process-protection report could not be read: " + why)
		}
		if len(body) > maxProtectionLine {
			return bad("it is too long")
		}
		dec := json.NewDecoder(strings.NewReader(body))
		if err := dec.Decode(&r); err != nil {
			return bad(err.Error())
		}
		if dec.More() {
			return bad("something follows it on the line")
		}
		if len(r.Controls) > maxReportedControls {
			return bad("it lists too many controls")
		}
		for _, c := range r.Controls {
			if c.ID == "" {
				return bad("a control has no id")
			}
		}
		return r, nil
	}
	return procprotect.Report{}, nil
}

type protectionRefused struct {
	missing  []procprotect.Control
	version  string
	declined bool
}

func (e *protectionRefused) Error() string {
	if e.declined {
		return "the missing process protection was not acknowledged, so nothing was started or changed"
	}
	return fmt.Sprintf("process protection is incomplete, and nobody has acknowledged that for version %s: %s. "+
		"Run `tenant service start` (or `tenant serve`) at a terminal to acknowledge it; `tenant doctor` shows every control",
		e.version, describeControls(e.missing))
}

func describeControls(cs []procprotect.Control) string {
	parts := make([]string, len(cs))
	for i, c := range cs {
		parts[i] = fmt.Sprintf("%s (%s) could not be applied: %s. That leaves this open: %s", c.Name, c.ID, c.Reason, c.Leaves)
	}
	return strings.Join(parts, " | ")
}

func pendingProtection(cfgDir, agentID string, r procprotect.Report, ver string) ([]procprotect.Control, error) {
	missing := r.Missing()
	if r.Disabled || len(missing) == 0 {
		return nil, nil
	}
	stg, err := loadSettings(cfgDir, agentID)
	if err != nil {
		return nil, fmt.Errorf("a process protection is missing (%s), and %s, which records whether that was acknowledged, cannot be read: %w",
			describeControls(missing), settingsPath(cfgDir, agentID), err)
	}
	var need []procprotect.Control
	for _, c := range missing {
		if _, ok := stg.Acknowledged(c.ID, c.Reason, ver); !ok {
			need = append(need, c)
		}
	}
	return need, nil
}

func askProtection(need []procprotect.Control, ver string, in *bufio.Reader, out io.Writer) bool {
	fmt.Fprintf(out, "\nProcess protection is incomplete. On this system Tenant %s could not apply:\n\n", ver)
	for _, c := range need {
		fmt.Fprintf(out, "  %s (%s)\n    why:   %s\n    open:  %s\n\n", c.Name, c.ID, c.Reason, c.Leaves)
	}
	fmt.Fprint(out, "Continue without it? [y/N] ")
	line, err := in.ReadString('\n')
	a := strings.ToLower(strings.TrimSpace(line))
	return err == nil && (a == "y" || a == "yes")
}

func recordProtection(cfgDir, agentID string, need []procprotect.Control, ver string, out io.Writer) error {
	path := settingsPath(cfgDir, agentID)
	stg, err := loadSettings(cfgDir, agentID)
	if err == nil {
		now := time.Now()
		for _, c := range need {
			stg.Acknowledge(c.ID, c.Reason, ver, now)
		}
		err = stg.Save(cfgDir, agentID)
	}
	if err != nil {
		return fmt.Errorf("the acknowledgement could not be recorded in %s, so Tenant would ask again and a service would not start: %w", path, err)
	}
	fmt.Fprintf(out, "Acknowledged, and recorded in %s. Tenant %s starts with a warning in its log until this is fixed.\n", path, ver)
	return nil
}

func acknowledgeProtection(cfgDir, agentID string, r procprotect.Report, ver string, in *bufio.Reader, out io.Writer, interactive bool) error {
	need, err := pendingProtection(cfgDir, agentID, r, ver)
	if err != nil || len(need) == 0 {
		return err
	}
	if !interactive {
		return &protectionRefused{missing: need, version: ver}
	}
	if !askProtection(need, ver, in, out) {
		return &protectionRefused{missing: need, version: ver, declined: true}
	}
	return recordProtection(cfgDir, agentID, need, ver, out)
}

func startGate(ctx context.Context, c *commonFlags, role string, visible bool) error {
	need, err := pendingProtection(c.cfgDir, c.agent, protection, version.Version)
	if err == nil && len(need) == 0 {
		return nil
	}
	in, out, interactive := ackConsole()
	interactive = interactive && visible
	switch {
	case err != nil:
	case !interactive:
		err = &protectionRefused{missing: need, version: version.Version}
	case !askProtection(need, version.Version, in, out):
		err = &protectionRefused{missing: need, version: version.Version, declined: true}
	default:
		release := borrowCommandLog(c)
		err = recordProtection(c.cfgDir, c.agent, need, version.Version, out)
		release()
	}
	if err != nil && !interactive {
		reportNotStarted(ctx, c, sysNotStartedUnprotected, role, err)
	}
	return err
}

func startUnseen(hidden bool) bool {
	_, _, interactive := ackConsole()
	return !interactive || hidden
}

func reportNotStarted(ctx context.Context, c *commonFlags, def *event.Def, role string, why error) {
	var short interface{ Brief() string }
	if errors.As(why, &short) {
		why = errors.New(short.Brief())
	}
	if err := toLogbook(ctx, c, def.Build(ctx, "role", role, "version", version.Version, "why", why)); err != nil {
		slog.Warn("the reason Tenant did not start could not be written to its log", "err", err)
	}
	if err := systemLog(fmt.Sprintf("Tenant %s (%s) did not start: %v", version.Version, role, why)); err != nil {
		slog.Warn("the reason Tenant did not start could not be written to the system's log", "err", err)
	}
}

func toLogbook(ctx context.Context, c *commonFlags, evs ...*event.Event) error {
	root := filepath.Join(c.dataDir, "logs")
	var cfg struct {
		Logs struct {
			Dir string `json:"dir"`
		} `json:"logs"`
	}
	if b, err := os.ReadFile(launchConfigPath(c.cfgDir)); err == nil && json.Unmarshal(b, &cfg) == nil && cfg.Logs.Dir != "" {
		root = expandPath(cfg.Logs.Dir)
	}
	if c.logDir != "" {
		root = expandPath(c.logDir)
	}
	hub, err := logs.Open(root, logs.Options{})
	if err != nil {
		return err
	}
	_, err = hub.OpenStore(nil)
	for _, e := range evs {
		hub.Emit(ctx, e)
	}
	if err == nil {
		err = logBookWritten(hub)
	}
	return errors.Join(err, hub.Close())
}

func logBookWritten(hub *logs.Hub) error {
	if hub.Root() == "" {
		return errors.New("the log folder could not be opened")
	}
	if why := hub.Degraded(); why != "" {
		return errors.New(why)
	}
	return hub.Flush()
}

func unrecorded(missing []procprotect.Control, why error) {
	for _, m := range missing {
		tail := fmt.Sprintf("; the record could not be written to the log book (%v)", why)
		if err := systemLog(fmt.Sprintf("Tenant %s (%s) is running without a process protection: %s (%s) could not be applied: %s. That leaves this open: %s. The record could not be written to its log book: %v",
			version.Version, runningCommand, m.Name, m.ID, m.Reason, m.Leaves, why)); err != nil {
			tail += fmt.Sprintf(" nor to the system's log (%v)", err)
		} else {
			tail += " and is in the system's log"
		}
		fmt.Fprintf(os.Stderr, "process protection: running without %s: %s. `tenant doctor` says what that leaves open%s\n", m.ID, m.Reason, tail)
	}
}

func borrowCommandLog(c *commonFlags) (release func()) {
	if commandLog != nil {
		return func() {}
	}
	prev := slog.Default()
	openOneShotLog(c)
	return func() {
		closeCommandLog()
		commandLog = nil
		event.Install(nil)
		logs.SetFallback(nil)
		slog.SetDefault(prev)
	}
}

var sysNotStartedUnprotected = catalog.System.Event(3030, event.Error, "Lifecycle", "{role} did not start: {why}", "role", "why", "version").
	Keywords("lifecycle").
	Doc("Tenant refused to start. The operating system could not apply one of its process protections, there was no terminal to ask at, and nobody had acknowledged that control failing for that reason in this version. why names the control, the system's reason and what its absence leaves open. The same line is in the system's own log: the Application event log on Windows, syslog or the journal elsewhere.",
		"A service or a scheduled start met a control the system refuses, on a system where that was never acknowledged, or after an update: a new version asks again.",
		"Run tenant service start (or tenant serve) at a terminal, read what is missing and answer the question. tenant doctor shows every control and why it is off.")

var sysStartedUnprotected = catalog.System.Event(2030, event.Warning, "Lifecycle", "Running without a process protection ({command}): {name} ({control}) could not be applied: {reason}", "control", "name", "reason", "leaves", "acknowledged", "version", "command").
	Keywords("lifecycle").
	Doc("A Tenant command started although the operating system could not apply one of its process protections. It is written once at every such start, by every command that opens Tenant's data (serve and the TUI, which first ask at a terminal and go ahead only on an acknowledgement, and every other command, which is not asked: chat, os, the plugin commands, eval and the rest); help, version, completion and a plain doctor or security audit open nothing and write nothing, and neither do eval's smoke and ui subsets and eval --list, which load no key and run no model. When the log book cannot take it (the log folder is unwritable, logbook.db does not open or a write fails), the command says so on stderr, terminal or not, and the line goes to the system's own log instead: the Application event log on Windows, syslog or the journal elsewhere. command is the command; leaves says what the missing control leaves open; acknowledged is when the operator said yes for this control, reason and version, empty when nobody did.",
		"The system refuses the control for the reason given. For serve and the TUI a person answered yes to \"Continue without it?\"; another command runs without asking.",
		"None if that is accepted. Removing the cause named in reason restores the protection at the next start; tenant doctor shows every control.")

func warnUnprotected(ctx context.Context, c *commonFlags, hub *logs.Hub, feed chan<- string) {
	missing := protection.Missing()
	if len(missing) == 0 {
		return
	}
	stg, _ := loadSettings(c.cfgDir, c.agent)
	defer func() {
		if err := logBookWritten(hub); err != nil {
			unrecorded(missing, err)
		}
	}()
	for _, m := range missing {
		ack, _ := stg.Acknowledged(m.ID, m.Reason, version.Version)
		sysStartedUnprotected.Log(ctx, "control", m.ID, "name", m.Name, "reason", m.Reason, "leaves", m.Leaves,
			"acknowledged", ack.At.Format(time.RFC3339), "version", version.Version, "command", runningCommand)
		select {
		case feed <- fmt.Sprintf("process protection: running without %s (%s): %s. Acknowledged %s; `tenant doctor` says what that leaves open",
			m.Name, m.ID, m.Reason, ack.At.Format("2006-01-02 15:04 UTC")):
		default:
		}
	}
}

var runningCommand string

var unprotectedLogged sync.Once

func sayUnprotected(m procprotect.Control) {
	fmt.Fprintf(os.Stderr, "process protection: running without %s: %s. `tenant doctor` says what that leaves open\n", m.ID, m.Reason)
}

var stderrAtTerminal = func() bool { return fileIsTerminal(os.Stderr) }

func logUnprotected(ctx context.Context, c *commonFlags) {
	missing := protection.Missing()
	if len(missing) == 0 {
		return
	}
	unprotectedLogged.Do(func() {
		stg, _ := loadSettings(c.cfgDir, c.agent)
		atTerminal := stderrAtTerminal()
		var evs []*event.Event
		for _, m := range missing {
			at := ""
			if ack, ok := stg.Acknowledged(m.ID, m.Reason, version.Version); ok {
				at = ack.At.Format(time.RFC3339)
			}
			evs = append(evs, sysStartedUnprotected.Build(ctx, "control", m.ID, "name", m.Name, "reason", m.Reason, "leaves", m.Leaves,
				"acknowledged", at, "version", version.Version, "command", runningCommand))
		}
		if err := toLogbook(ctx, c, evs...); err != nil {
			unrecorded(missing, err)
			return
		}
		for _, m := range missing {
			if atTerminal {
				sayUnprotected(m)
			}
		}
	})
}
