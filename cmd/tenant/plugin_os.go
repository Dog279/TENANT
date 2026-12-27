package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"tenant/internal/approval"
	"tenant/internal/cmdreg"
	"tenant/internal/memory/skills"
	"tenant/internal/memory/soul"
	"tenant/internal/model"
	"tenant/internal/model/backend/claudecode"
	"tenant/internal/peering"
	"tenant/internal/plugins/osys"
)

func osPlugin() *pluginDescriptor {
	return &pluginDescriptor{
		ID:          "os",
		Events:      osys.Events,
		Flags:       bindOSFlags,
		On:          func(pf *pluginFlags) bool { return osFlagsOf(pf).on },
		ApplyConfig: applyOSConfig,
		Grants:      osGrants,
		Launch:      launchOS,
		Eval:        evalOS,
		Title:       "OS access (sysinfo, files, gated shell)",
		Version:     1,
		Tools: func() []model.ToolSpec {
			return append(osys.NewDispatcher(nil, osys.Policy{}).Tools(), osys.SkillScriptTool())
		},
		Configure: func() skillKind {
			return skillKind{ID: "os", Label: "OS access (sysinfo, files, gated shell)", Wired: true}
		},
		SetupOnly:  true,
		SetupOrder: 10,
		Actions: map[string]string{
			"os_exec":      catExec,
			"os_python":    catExec,
			"skill_script": catExec,
			"os_write":     catWrite, "os_append": catWrite, "os_edit": catWrite, "os_mkdir": catWrite,
			"os_exec_dangerous": catDestructive,
			"os_write_outside":  catDestructive,
		},
		Doctor: []doctorCheck{
			{"os_processes tool", checkOSProcesses},
		},
		CLI: []*cliCommand{
			{Names: []string{"os"}, Section: "plugins", Run: cmdOS,
				Summary: "the agent inspects the machine and runs shell commands",
				Rows:    []cmdreg.Row{{Syntax: `os "<task>"`, Desc: "the agent inspects the machine + runs shell commands (read; --allow-exec to run)"}}},
		},
	}
}

type osFlags struct {
	on         bool
	allowExec  bool
	allowWrite bool
	writeRoots string
	denyRoots  string
}

func osFlagsOf(pf *pluginFlags) *osFlags { return flagsOf[osFlags](pf, "os") }

func bindOSFlags(fs *flag.FlagSet) any {
	f := &osFlags{}
	fs.BoolVar(&f.on, "os", false, "enable the OS plugin (sysinfo, file read, dir list, processes, gated shell exec)")
	fs.BoolVar(&f.allowExec, "os-allow-exec", false, "permit os_exec (run shell commands) — destructive ones still need confirm")
	fs.BoolVar(&f.allowWrite, "os-allow-write", false, "permit os_write/os_edit/os_append/os_make_dir (file writes)")
	fs.StringVar(&f.writeRoots, "os-write-roots", "", "comma-separated directories the file tools may WRITE to (default: Tenant's config and data dirs, the operator's Desktop/Documents/Downloads, and the temp dir). Tenant's own control and secret files stay off limits either way.")
	fs.StringVar(&f.denyRoots, "os-deny-roots", "", "comma-separated directories the file tools may never touch, read OR write (default: Windows/Program Files/ProgramData). A sandboxed command cannot open the ones named here either, and a command that names one is refused")
	return f
}

func applyOSConfig(pf *pluginFlags, s savedConfig) {
	if !s.set["os"] {
		osFlagsOf(pf).on = true
	}
}

func osGrants(pf *pluginFlags) map[string]string {
	f := osFlagsOf(pf)
	g := map[string]string{}
	if f.allowExec {
		g[catExec] = "--os-allow-exec"
	}
	if f.allowWrite {
		g[catWrite] = "--os-allow-write"
	}
	return g
}

func init() {
	readOnlyExec = osys.ReadOnly
	approval.RequireExplicit("skill_script")
}

func launchOS(_ context.Context, e *pluginEnv) ([]plugin, func(), error) {
	svc, err := osys.Open(osExecConfig(e.c.cfgDir, e.c.dataDir, e.confirm))
	if err != nil {
		return nil, nil, nil
	}
	f := osFlagsOf(e.pf)
	defaultExecProfiles.SetSecrets(execSecretRoots(e.c, e.pf, e.c.lc))
	d := osys.NewDispatcher(svc, osys.Policy{
		AllowExec:  e.gateAllow(f.allowExec),
		AllowWrite: e.gateAllow(f.allowWrite),
		Confirm:    e.confirm,
		Roots:      resolveOSRoots(e.pf, e.c.cfgDir, e.c.dataDir, e.c.logsRoot(), e.c.lc),
		OnSecret:   newSecretRefusals().note,
		OnProcess:  auditForeignProcess(e.c.cfgDir, e.c.dataDir),
		Before:     aroundFleet(e.confirm),
	})
	closeAll := svc.Close
	if e.c.dataDir != "" && e.confirm != nil {
		if st, err := skills.Open(filepath.Join(e.c.dataDir, "skills.db")); err == nil {
			d.WithSkillScripts(skillScripts{st: st, dataDir: e.c.dataDir, agentID: e.c.agent})
			closeAll = func() { svc.Close(); _ = st.Close() }
		}
	}
	return []plugin{d}, closeAll, nil
}

func evalOS(pf *pluginFlags, _ *commonFlags, explicit map[string]bool) bool {
	f := osFlagsOf(pf)
	if explicit["os"] || f.on {
		return false
	}
	f.on, f.allowExec, f.allowWrite = true, true, true
	return true
}

func checkOSProcesses(_ context.Context, _ *doctorEnv) checkResult {
	tool := "ps"
	if runtime.GOOS == "windows" {
		tool = "tasklist"
	}
	path, err := exec.LookPath(tool)
	if err != nil {
		fix := "install procps (Alpine: apk add procps; Debian: apt install procps)"
		if runtime.GOOS == "windows" {
			fix = "tasklist ships with Windows by default — check PATH"
		}
		return checkResult{Status: statusWarn,
			Detail: fmt.Sprintf("%s not found on PATH — os_processes tool will fail at runtime", tool),
			Fix:    fix}
	}
	return checkResult{Status: statusOK, Detail: tool + " at " + path}
}

func resolveOSRoots(pf *pluginFlags, cfgDir, dataDir, logsRoot string, lc *launchConfig) osys.Roots {
	closed := splitRoots(osFlagsOf(pf).denyRoots)
	write := splitRoots(osFlagsOf(pf).writeRoots)
	if len(write) == 0 {
		seen := map[string]bool{}
		add := func(p string) {
			if p == "" || seen[strings.ToLower(p)] {
				return
			}
			seen[strings.ToLower(p)] = true
			write = append(write, p)
		}
		add(cfgDir)
		add(dataDir)
		home, _ := os.UserHomeDir()
		for _, p := range userWriteRoots(home) {
			add(p)
		}
	}
	protect, secret := fileToolGuards(cfgDir, dataDir, logsRoot, pf, lc)
	return osys.Roots{Deny: append(osys.DefaultDeny(), closed...), Write: write, Protect: protect, Secret: append(secret, closed...)}
}

func splitRoots(v string) []string {
	var out []string
	for _, part := range strings.Split(v, ",") {
		if p := strings.TrimSpace(part); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func userWriteRoots(home string) []string {
	var out []string
	if home != "" {
		for _, sub := range []string{"Desktop", "Documents", "Downloads"} {
			out = append(out, filepath.Join(home, sub))
		}
	}
	if tmp := os.TempDir(); tmp != "" {
		out = append(out, tmp)
	}
	return out
}

func fileToolGuards(cfgDir, dataDir, logsRoot string, pf *pluginFlags, lc *launchConfig) (protect, secret []string) {
	add := func(list *[]string, paths ...string) {
		for _, p := range paths {
			if p = strings.TrimSpace(p); p != "" {
				*list = append(*list, expandHome(p))
			}
		}
	}
	if cfgDir != "" {
		settings := settingsPath(cfgDir, "*")
		peerCert, _ := peering.CertPaths(cfgDir)
		add(&protect, settings, settings+".*.tmp", soul.SoulDir(cfgDir), peerCert, chainAnchorPath(cfgDir))
		add(&protect, fleetLockPaths(cfgDir)...)
		for _, f := range pluginConfigFiles(cfgDir) {
			add(&protect, f, f+".*")
		}
		add(&secret, launchConfigPath(cfgDir), mcpCacheDir(cfgDir))
		add(&secret, filepath.Join(cfgDir, "child"), childSystemDir())
	}
	if dataDir != "" {
		db := filepath.Join(dataDir, "skills.db")
		add(&protect, filepath.Join(dataDir, "skills"), filepath.Join(dataDir, cronSetupDir), cronHistoryPath(dataDir), cronHistoryPath(dataDir)+".*", db, db+"-wal", db+"-shm")
		add(&secret, filepath.Join(dataDir, ownChecksRoot), filepath.Join(dataDir, "eval-artifacts"))
	}
	managed, _ := managedSecrets(cfgDir, dataDir)
	for _, m := range managed {
		add(&secret, m.path)
	}
	add(&protect, claudecode.LedgerPath())
	add(&protect, programFiles(exePath())...)
	home, homeErr := os.UserHomeDir()
	if homeErr == nil && runtime.GOOS == "windows" {
		add(&protect, filepath.Join(home, "Documents", "WindowsPowerShell"), filepath.Join(home, "Documents", "PowerShell"))
	}
	add(&secret, pointedSecrets(pf, lc)...)
	if lc != nil {
		add(&secret, lc.Dashboard.TLSKey)
	}
	if dir := os.Getenv("CLAUDE_CONFIG_DIR"); dir != "" {
		add(&secret, dir)
	} else if homeErr == nil {
		add(&secret, filepath.Join(home, ".claude"), filepath.Join(home, ".claude.json"))
	}
	add(&secret, credentialStoreRoots()...)
	add(&secret, tenantDatabases(dataDir, logsRoot)...)
	return protect, secret
}

func ownerReadGuard(c *commonFlags, pf *pluginFlags) func(path string) error {
	_, secret := fileToolGuards(c.cfgDir, c.dataDir, c.logsRoot(), pf, c.lc)
	r := osys.Roots{Secret: secret}
	return func(p string) error {
		err := r.Check(p, false)
		if err != nil && strings.Contains(err.Error(), "holds secrets") {
			return fmt.Errorf("refused: %s holds secrets or is a database Tenant keeps open; Tenant does not read it in, because opening it here would drop Tenant's lock on it or copy a secret into the conversation", p)
		}
		return err
	}
}

func pointedSecrets(pf *pluginFlags, lc *launchConfig) []string {
	var out []string
	for _, d := range plugins().All() {
		if d.PointedSecrets == nil {
			continue
		}
		var settings map[string]string
		if lc != nil && lc.Skills[d.ID] != nil {
			if settings = lc.Skills[d.ID].Settings; settings == nil {
				settings = map[string]string{}
			}
		}
		out = append(out, d.PointedSecrets(pf, settings)...)
	}
	return out
}

func tenantDatabases(dataDir, logsRoot string) []string {
	if logsRoot == "" && dataDir != "" {
		logsRoot = filepath.Join(dataDir, "logs")
	}
	var dirs []string
	for _, d := range []string{dataDir, logsRoot} {
		if d != "" {
			dirs = append(dirs, d)
		}
	}
	var out []string
	for _, d := range dirs {
		for _, pattern := range []string{"*.db", "*.db-wal", "*.db-shm", "*.db-journal", "*.db.corrupt-*"} {
			out = append(out, filepath.Join(d, pattern))
		}
	}
	return out
}
