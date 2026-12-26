package main

import (
	"context"
	"strings"

	"tenant/internal/logs"
	"tenant/internal/logs/catalog"
	"tenant/internal/logs/event"
	"tenant/internal/plugins/osys"
	"tenant/internal/sandbox"
)

func auditDenies(cfgDir string, cfg logsConfig) func() bool {
	return func() bool {
		policy := cfg.Security.OnFailure
		if lc, err := loadLaunchConfig(cfgDir); err == nil {
			policy = lc.Logs.Security.OnFailure
		}
		return strings.EqualFold(strings.TrimSpace(policy), "deny")
	}
}

func auditExec(ctx context.Context, backend string, cmd sandbox.Command, enforce bool, res sandbox.Result, err error) {
	actor := "agent"
	if cmd.Surface == surfaceCronShell {
		actor = "cron"
	}
	ctx = context.WithoutCancel(ctx)
	command := logs.Scrub(commandText(cmd))
	who := []any{"actor", actor, "surface", cmd.Surface}
	kv := append([]any{"command", command, "backend", backend, "exit", res.ExitCode, "timed_out", res.TimedOut}, who...)
	if err != nil {
		kv = append(kv, "err", err)
	}
	kv = append(kv, confinementFields(res.Confinement)...)
	_ = catalog.ExecRan.Audit(ctx, kv...)
	switch {
	case res.Escalated:
		why := "approved"
		if !enforce {
			why = "dry_run"
		}
		where := "on the host"
		if res.Confinement != nil {
			where = "in a container with one more grant"
		}
		_ = catalog.ExecEscalated.Audit(ctx, append([]any{"command", command, "backend", backend, "violations", describeViolations(res), "why", why, "where", where}, who...)...)
	case res.Refused():
		_ = catalog.ExecRefused.Audit(ctx, append([]any{"command", command, "backend", backend, "violations", describeViolations(res)}, who...)...)
	}
}

func auditForeignProcess(cfgDir, dataDir string) func(ctx context.Context, asked string, r *osys.ForeignProcess) {
	return func(ctx context.Context, asked string, r *osys.ForeignProcess) {
		p, surface := turnExecProfile(ctx, cfgDir, dataDir)
		_ = catalog.ExecRefused.Audit(context.WithoutCancel(ctx), "command", clipLog(asked), "backend", p.Backend,
			"violations", "process: "+r.ID+" was started outside the sandbox by another conversation", "actor", "agent", "surface", surface)
	}
}

func confinementFields(c *sandbox.Confinement) []any {
	if c == nil {
		return nil
	}
	kv := []any{"image", c.Image, "image_id", c.ImageID, "user", c.User}
	if c.HostUser != "" {
		kv = append(kv, "host_user", c.HostUser)
	}
	return append(kv,
		"mounts", strings.Join(c.Mounts, "; "),
		"network", c.Network, "limits", c.Limits, "env", strings.Join(c.Env, " "),
		"output_bytes", c.OutputBytes, "output_capped", c.Capped,
		"elapsed_ms", c.Elapsed.Milliseconds())
}

func auditRelayExec(ev *event.Def, on bool, surface string) {
	mode := "off"
	if on {
		mode = "on"
	}
	_ = ev.Audit(context.Background(), "mode", mode, "actor", "operator", "surface", surface)
}
