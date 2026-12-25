package main

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"tenant/internal/fleet"
	"tenant/internal/model"
	"tenant/internal/plugins/desktop"
	"tenant/internal/plugins/osys"
	"tenant/internal/plugins/web"
	"tenant/internal/sandbox"
)

const surfaceChild = "fleet"

func childDataDir(dir string) string { return filepath.Clean(dir) + "-data" }

func childMemoryDir(dir string) string { return filepath.Join(dir, "memory") }

type desktopWatch struct {
	master atomic.Bool
	access *accessWatch

	mu      sync.Mutex
	last    bool
	started bool
}

const (
	desktopByMachine = "a command on this machine"
	desktopByMaster  = "the master, over the link"
)

func (w *desktopWatch) fromMaster(bool) { w.master.Store(true) }

func (w *desktopWatch) look(ctx context.Context, current func() (fleet.Child, error), audit *fleet.AuditLog, mux *toolMux) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.access.look(ctx)
	first := !w.started
	w.started = true
	cur, err := current()
	if err != nil || cur.Desktop == w.last {
		return
	}
	word := map[bool]string{true: "on", false: "off"}
	from, by := word[w.last], desktopByMachine
	if first {
		from = ""
	}
	if w.master.Swap(false) {
		by = desktopByMaster
	}
	w.last = cur.Desktop
	_, _, _ = mux.SetEnabled("desktop", w.last)
	said := "by " + by
	if err := audit.DesktopChanged(by, from, word[w.last]); err != nil {
		said += " (the audit log did not take the record: " + err.Error() + ")"
	}
	desktop.Switched.Log(ctx, "state", word[w.last], "by", said)
}

func buildChildMux(ctx context.Context, dir string, confirm confirmFunc, current func() (fleet.Child, error), log *slog.Logger) (mux *toolMux, stop func()) {
	data := childDataDir(dir)
	c := &commonFlags{backend: "echo", cfgDir: dir, dataDir: data}
	if err := c.applyLaunchConfig(); err != nil {
		log.Warn("fleet child: config.json was not loaded; SQL, the wiki, iMessage and local MCP servers are not served", "err", err)
		c.lc = nil
	}
	mux = newToolMux()

	roots := childRootsNow(dir, c.lc, current)
	svc, _ := osys.Open(childExecConfig(dir, data, confirm, current, roots))
	mux.Add("os", childOS{svc: svc, policy: func() osys.Policy { return osys.Policy{Confirm: confirm, Roots: roots()} }})

	browser := newLazyWeb(webConfig(dir, data, &pluginFlags{}, c.lc), web.Policy{Confirm: confirm}, filepath.Join(data, "screenshots"), nil, nil, log)
	mux.Add("web", browser)

	if desktop.Built {
		mux.Add("desktop", desktop.NewDispatcher(desktop.New(desktop.NativeIn(closedRunDir(data, "screen"))), desktop.Policy{
			On: func() bool {
				cur, err := current()
				return err == nil && cur.Desktop
			},
			HowOn:   "`tenant child desktop enable` on that machine, or Computer use on its page of the master's dashboard",
			Confirm: confirm,
			Present: func(context.Context) bool { return true },
			Own:     ownDashboard,

			HowAccess: childHowAccess(),
		}))
		if cur, err := current(); err != nil || !cur.Desktop {
			_, _, _ = mux.SetEnabled("desktop", false)
		}
	}

	stop = func() {
		svc.Close()
		browser.Close()
	}
	mux.AddCleanup(stop)
	if c.lc == nil {
		return mux, stop
	}

	e := &pluginEnv{c: c, pf: &pluginFlags{}, confirm: confirm, log: log, wiki: &wikiLive{}}
	e.readCheck, e.saveCheck = childWikiChecks(roots)
	for _, id := range []string{"sql", "wiki", "imessage"} {
		sc := c.lc.Skills[id]
		if sc == nil || !sc.Enabled {
			continue
		}
		if id == "wiki" {
			router, err := finishModelRouter(model.NewEmptyRegistry(), c, log, nil)
			if err != nil {
				log.Warn("fleet child: the wiki is not served: no embedder", "err", err)
				continue
			}
			e.router = router
		}
		d, _ := plugins().Get(id)
		p, cleanup, err := relaunchFromConfig(ctx, d, e)
		if err != nil {
			if !errors.Is(err, errNotConfigured) {
				log.Warn("fleet child: a configured plugin did not start and is not served", "plugin", id, "err", err)
			}
			continue
		}
		mux.Add(id, p)
		mux.AddCleanup(cleanup)
	}

	mux.SetMCPDeps(mcpRuntimeDeps{Ctx: ctx, Confirm: confirm, Log: log})
	registerMCPServers(mux, c.lc, dir, data)
	return mux, stop
}

func childRootsNow(dir string, lc *launchConfig, current func() (fleet.Child, error)) func() osys.Roots {
	return func() osys.Roots {
		var more []string
		if cur, err := current(); err == nil {
			more = cur.SecretPaths
		}
		return childRoots(dir, lc, more)
	}
}

func childRunsCommand(action string) bool {
	_, declared := plugins().ActionCategory(action)
	return !declared || strings.HasPrefix(action, "os_exec") || slices.Contains(desktop.Acts, action)
}

func childExecProfile(dir, data string, current func() (fleet.Child, error), roots func() osys.Roots) func(context.Context) (execProfile, string, error) {
	return func(context.Context) (execProfile, string, error) {
		cur, err := current()
		if err != nil {
			return execProfile{}, surfaceChild, err
		}
		p := execProfile{Backend: cur.Sandbox, Policy: sandbox.Policy{DenyRoots: tenantDenyRoots(dir, data), Env: envAllowlist(nil, nil)}}
		if p.Backend != "host" {
			p.Policy.Enforce = true
			applyConfinedDefaults(&p)
			p.Policy.DenyRoots = dedupeNonEmpty(append(p.Policy.DenyRoots, namedNow(roots().Secret)...)...)
		}
		return p, surfaceChild, nil
	}
}

func childExecConfig(dir, data string, confirm confirmFunc, current func() (fleet.Child, error), roots func() osys.Roots) osys.Config {
	defaultExecProfiles.SetSecrets(roots().Secret)
	profile := childExecProfile(dir, data, current, roots)
	return osys.Config{
		Runner: func(ctx context.Context, command string, timeout time.Duration) (string, error) {
			p, surface, err := profile(ctx)
			if err != nil {
				return "", err
			}
			return profileRunner(p, surface, confirm)(ctx, command, timeout)
		},
		Starter: profileStarter(profile),
		ProcDir: filepath.Join(data, "proc"),
	}
}

type childOS struct {
	svc    *osys.Service
	policy func() osys.Policy
}

func (o childOS) Tools() []model.ToolSpec {
	return slices.DeleteFunc(osys.NewDispatcher(nil, osys.Policy{}).Tools(), func(t model.ToolSpec) bool { return t.Name == "os_python" })
}

func (o childOS) Dispatch(ctx context.Context, call model.ToolCall) (string, bool, error) {
	var a struct {
		Path string `json:"path"`
	}
	if json.Unmarshal(call.Arguments, &a) == nil && strings.TrimSpace(a.Path) != "" {
		refuse := notAFilePath(runtime.GOOS, a.Path, "")
		if !refuse {
			target, _ := osys.Roots{}.Resolve(a.Path, false)
			refuse = notAFilePath(runtime.GOOS, "", target)
		}
		if refuse {
			return "refused: " + a.Path + " names a device, a share or a volume, not a file on this machine's own disks. " +
				"The file tools of a fleet machine take ordinary local paths only: such a name can be a second way to a file the machine keeps secret. " +
				"This is a hard boundary, it is not approvable", true, nil
		}
	}
	if !asksSized(call.Arguments) {
		ctx = osys.WithPlainPages(ctx)
	}
	return osys.NewDispatcher(o.svc, o.policy()).Dispatch(ctx, call)
}

func asksSized(args json.RawMessage) bool {
	var a struct {
		Sized bool `json:"sized"`
	}
	return json.Unmarshal(args, &a) == nil && a.Sized
}

func notAFilePath(goos, given, resolved string) bool {
	if goos != "windows" {
		return false
	}
	for _, p := range []string{given, resolved} {
		if p = strings.ReplaceAll(strings.TrimSpace(p), "/", `\`); strings.HasPrefix(p, `\\`) {
			return true
		}
	}
	return false
}

func childWikiChecks(roots func() osys.Roots) (read, save func(string, fs.FileInfo) error) {
	read = func(p string, opened fs.FileInfo) error { return fileToolReadCheck(roots())(p, opened) }
	save = func(p string, opened fs.FileInfo) error { return fileToolSaveCheck(roots())(p, opened) }
	return read, save
}

func childRoots(dir string, lc *launchConfig, more []string) osys.Roots {
	secret := append([]string{dir}, machineSecrets(runtime.GOOS, os.Getenv)...)
	for _, p := range pointedSecrets(&pluginFlags{}, lc) {
		if p = strings.TrimSpace(p); p != "" {
			secret = append(secret, expandHome(p))
		}
	}
	for _, home := range accountHomes(runtime.GOOS, os.Getenv, accountDatabase()) {
		roaming, local := "", ""
		if runtime.GOOS == "windows" {
			roaming, local = filepath.Join(home, "AppData", "Roaming"), filepath.Join(home, "AppData", "Local")
			secret = append(secret, filepath.Join(roaming, "Microsoft", "Protect"), filepath.Join(roaming, "Microsoft", "Crypto"),
				filepath.Join(roaming, "Microsoft", "Vault"), filepath.Join(local, "Microsoft", "Vault"),
				filepath.Join(roaming, "Microsoft", "Windows", "PowerShell", "PSReadLine"))
		}
		secret = append(secret, credentialStoresIn(home, roaming, local)...)
		for _, rel := range []string{".password-store", ".local/share/keyrings", ".vault-token",
			".*_history", ".zhistory", ".histfile", ".local/share/fish/fish_history", ".local/share/powershell/PSReadLine"} {
			secret = append(secret, filepath.Join(home, filepath.FromSlash(rel)))
		}
	}
	return osys.Roots{
		Deny:    childDenyRoots(runtime.GOOS),
		Secret:  append(secret, more...),
		Protect: dedupeNonEmpty(append(programFiles(exePath()), childUnitFiles(dir)...)...),
	}
}

func childDenyRoots(goos string) []string {
	switch goos {
	case "linux":
		return []string{"/proc", "/sys", "/dev"}
	case "darwin":
		return []string{"/dev"}
	}
	return nil
}

func machineSecrets(goos string, env func(string) string) []string {
	switch goos {
	case "windows":
		root, data, drive := env("SystemRoot"), env("ProgramData"), env("SystemDrive")
		if root == "" {
			root = `C:\Windows`
		}
		if data == "" {
			data = `C:\ProgramData`
		}
		if drive == "" {
			drive = `C:`
		}
		return []string{
			root + `\System32\config`,
			root + `\NTDS`,
			root + `\System32\Microsoft\Protect`,
			root + `\repair`, root + `\Panther`, root + `\System32\Sysprep`,
			data + `\Microsoft\Crypto`, data + `\Microsoft\Vault`,
			data + `\ssh\ssh_host_*_key`,
			data + `\docker\containers`, data + `\docker\swarm`,
			drive + `\pagefile.sys`, drive + `\hiberfil.sys`, drive + `\swapfile.sys`,
		}
	case "darwin":
		return append(sandbox.MachineSecretRoots(), "/etc/master.passwd", "/var/db/dslocal/nodes/Default/users",
			"/etc/krb5.keytab", "/etc/ssh/ssh_host_*_key")
	}
	return []string{"/etc/shadow", "/etc/shadow-", "/etc/gshadow", "/etc/gshadow-", "/etc/security/opasswd",
		"/etc/krb5.keytab", "/etc/ssh/ssh_host_*_key", "/etc/ssl/private", "/etc/pki/tls/private", "/etc/letsencrypt",
		"/etc/NetworkManager/system-connections", "/etc/wpa_supplicant", "/var/lib/sss/db", "/var/lib/sss/secrets",
		"/var/lib/docker/containers", "/var/lib/docker/swarm"}
}

var accountDatabase = (&accountDB{read: readAccountDatabase, now: time.Now, keep: accountDatabaseKeep}).get

const accountDatabaseKeep = 5 * time.Second

type accountDB struct {
	read func() string
	now  func() time.Time
	keep time.Duration

	mu   sync.Mutex
	text string
	at   time.Time
}

func (d *accountDB) get() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	if now := d.now(); d.at.IsZero() || now.Sub(d.at) >= d.keep {
		d.at = now
		if text := d.read(); strings.TrimSpace(text) != "" {
			d.text = text
		}
	}
	return d.text
}

func accountHomes(goos string, env func(string) string, db string) []string {
	var homes, parents []string
	switch goos {
	case "windows":
		root, drive := env("SystemRoot"), env("SystemDrive")
		if root == "" {
			root = `C:\Windows`
		}
		if drive == "" {
			drive = `C:`
		}
		parents = []string{drive + `\Users`, root + `\ServiceProfiles`}
	case "darwin":
		homes, parents = []string{"/var/root"}, []string{"/Users"}
	default:
		homes, parents = []string{"/root"}, []string{"/home"}
	}
	if home, err := os.UserHomeDir(); err == nil {
		homes = append(homes, home)
	}
	for _, parent := range parents {
		entries, _ := os.ReadDir(parent)
		for _, e := range entries {
			if e.IsDir() || e.Type()&os.ModeSymlink != 0 {
				homes = append(homes, filepath.Join(parent, e.Name()))
			}
		}
	}
	homes = append(homes, databaseHomes(goos, db)...)
	slices.Sort(homes)
	return slices.Compact(homes)
}

func databaseHomes(goos, db string) []string {
	var homes []string
	for _, line := range strings.Split(db, "\n") {
		home := strings.TrimSpace(line)
		switch goos {
		case "windows":
			home = strings.TrimRight(strings.ReplaceAll(home, "/", `\`), `\`)
			if len(home) < 4 || home[1] != ':' || home[2] != '\\' {
				continue
			}
		case "darwin":
			i := strings.IndexAny(home, " \t")
			if i < 0 {
				continue
			}
			home = cleanUnixHome(home[i:])
		default:
			fields := strings.Split(home, ":")
			if len(fields) < 6 || strings.HasPrefix(home, "#") {
				continue
			}
			home = cleanUnixHome(fields[5])
		}
		if home != "" {
			homes = append(homes, home)
		}
	}
	return homes
}

func cleanUnixHome(home string) string {
	if home = strings.TrimSpace(home); !strings.HasPrefix(home, "/") {
		return ""
	}
	switch home = path.Clean(home); home {
	case "/", "/nonexistent", "/dev/null":
		return ""
	}
	return home
}
