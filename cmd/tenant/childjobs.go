package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"tenant/internal/fleet"
	"tenant/internal/model"
	"tenant/internal/plugins/osys"
	"tenant/internal/sandbox"
)

const (
	childJobAction       = "os_exec"
	childJobTail         = 2000
	childJobOutputCap    = 16 << 10
	childJobContainerCap = 8 << 20
)

type childJobTool struct {
	profile func(context.Context) (execProfile, string, error)
	named   func(command string) error
	confirm confirmFunc
}

type jobOutcomeKey struct{}

type jobOutcome struct {
	ran, timedOut, unstarted bool
	exit                     int
}

type childJobArgs struct {
	Command string `json:"command"`
	Timeout int64  `json:"timeout"`
}

func (childJobTool) All() []model.ToolSpec { return nil }

func (t childJobTool) Dispatch(ctx context.Context, call model.ToolCall) (string, bool, error) {
	var a childJobArgs
	if err := json.Unmarshal(call.Arguments, &a); err != nil {
		return "", true, fmt.Errorf("refused: the job cannot be read: %w", err)
	}
	if a.Command == "" || a.Timeout < 1 {
		return "", true, errors.New("refused: a job needs a command and a time limit")
	}
	if bad, why := osys.Classify(a.Command); bad {
		return "", true, fmt.Errorf("refused: the command looks destructive (%s): a scheduled job does not run it", why)
	}
	if t.named != nil {
		if err := t.named(a.Command); err != nil {
			return err.Error(), true, nil
		}
	}
	if !t.confirm(ctx, childJobAction, a.Command) {
		return "", true, errors.New("blocked: this machine does not let its master run this command")
	}
	p, surface, err := t.profile(ctx)
	if err != nil {
		return "", true, err
	}
	be, err := profileBackend(ctx, p, surface)
	if err != nil {
		return "", true, fmt.Errorf("sandbox: the %s exec profile's backend %q is unavailable, so the job was not run (fail closed): %w", surface, p.Backend, err)
	}
	pol := p.Policy
	pol.Limits.Wall = time.Duration(a.Timeout) * time.Second
	pol.Limits.MaxOutputBytes = childJobOutputLimit(be.Name())
	if pol.WorkDir, err = commandWorkDir(ctx, be, surface, pol.WorkDir); err != nil {
		return "", true, err
	}
	return childJobExec(ctx, be, sandbox.Command{Shell: a.Command, Surface: surface}, pol)
}

func childJobExec(ctx context.Context, be sandbox.Backend, cmd sandbox.Command, pol sandbox.Policy) (string, bool, error) {
	out, _ := ctx.Value(jobOutcomeKey{}).(*jobOutcome)
	if out == nil {
		out = &jobOutcome{}
	}
	*out = jobOutcome{ran: true, unstarted: true}
	res, err := execute(ctx, be, cmd, pol, nil)
	if err != nil {
		return fmt.Sprintf("%s\nsandbox: the %s backend could not start the command: %v", res.Output, be.Name(), err), true, nil
	}
	*out = jobOutcome{ran: true, timedOut: res.TimedOut, exit: res.ExitCode}
	return res.Output + runNotes(res) + childJobSandboxNote(res, pol.Enforce), res.TimedOut || res.ExitCode != 0, nil
}

func childJobSandboxNote(res sandbox.Result, enforce bool) string {
	switch {
	case res.Escalated:
		return "\n[" + escalationNote(res, enforce) + "]"
	case len(res.Violations) > 0:
		return "\n[sandbox: " + describeViolations(res) + "]"
	}
	return ""
}

func childJobOutputLimit(backend string) int {
	if backend == "container" {
		return childJobContainerCap
	}
	return childJobOutputCap
}

func childJobRun(tools fleet.Tools) func(ctx context.Context, call string, job fleet.JobSpec) fleet.JobOutcome {
	return func(ctx context.Context, call string, job fleet.JobSpec) fleet.JobOutcome {
		args, err := json.Marshal(childJobArgs{Command: job.Command, Timeout: job.TimeoutS})
		if err != nil {
			return fleet.JobOutcome{End: fleet.JobNotStarted, Tail: err.Error()}
		}
		var o jobOutcome
		text, _, err := tools.Dispatch(context.WithValue(ctx, jobOutcomeKey{}, &o),
			model.ToolCall{ID: call, Name: childJobAction, Arguments: args})
		if err != nil {
			text += err.Error()
		}
		var out fleet.JobOutcome
		out.Tail, out.Clipped = clipTail(text, childJobTail)
		switch {
		case !o.ran:
			out.End = fleet.JobRefused
		case o.timedOut:
			out.End = fleet.JobTimedOut
		case errors.Is(ctx.Err(), context.Canceled):
			out.End = fleet.JobStopped
		case o.unstarted:
			out.End = fleet.JobNotStarted
		default:
			out.End, out.Exit = fleet.JobEnded, o.exit
		}
		return out
	}
}

func childSecretNames(dir string, current func() (fleet.Child, error)) func(command string) error {
	lc, _ := loadLaunchConfig(dir)
	roots := childRootsNow(dir, lc, current)
	return func(command string) error { return roots().Named(command, "", "this command names it") }
}

func childJobsConfig(dir string, gate *fleet.Gate, audit *fleet.AuditLog, log *slog.Logger) fleet.JobRunnerConfig {
	tool := childJobTool{
		profile: childExecProfile(dir, childDataDir(dir), gate.Current),
		named:   childSecretNames(dir, gate.Current),
		confirm: gate.Confirm,
	}
	return fleet.JobRunnerConfig{
		Dir:    dir,
		Audit:  audit,
		Action: childJobAction,
		Run:    childJobRun(gate.Tools(tool)),
		Tick:   childPoll,
		Late:   300 * childPoll,
		Tell: func(warn bool, line string, kv ...any) {
			if warn {
				log.Warn(line, kv...)
				return
			}
			log.Info(line, kv...)
		},
	}
}

func startChildJobs(ctx context.Context, dir string, gate *fleet.Gate, audit *fleet.AuditLog, mux *toolMux, trial bool, log *slog.Logger) *fleet.JobRunner {
	ctx, stop := context.WithCancel(ctx)
	cfg := childJobsConfig(dir, gate, audit, log)
	cfg.Trial = trial
	jobs := fleet.StartJobs(ctx, cfg)
	mux.AddCleanup(func() {
		stop()
		jobs.Wait()
	})
	return jobs
}
