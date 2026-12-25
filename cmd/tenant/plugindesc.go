package main

import (
	"context"
	"flag"
	"fmt"
	"io/fs"
	"log/slog"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"tenant/internal/model"
	"tenant/internal/pluginreg"
)

type pluginDescriptor struct {
	ID      string
	Title   string
	Version int

	Tools func() []model.ToolSpec

	Configure  func() skillKind
	SetupOnly  bool
	SetupOrder int

	Flags       func(fs *flag.FlagSet) any
	On          func(pf *pluginFlags) bool
	ApplyConfig func(pf *pluginFlags, s savedConfig)
	ExpandPaths func(pf *pluginFlags)
	Grants      func(pf *pluginFlags) map[string]string
	Launch      func(ctx context.Context, e *pluginEnv) (built []plugin, cleanup func(), err error)
	Prepare     func(pf *pluginFlags, ensureDir func(label, dir string), lines *[]string)
	Eval        func(pf *pluginFlags, c *commonFlags, explicit map[string]bool) bool

	Actions map[string]string

	StubHint string
	PerAgent bool
	Activate func(ctx context.Context, e *pluginEnv) (plugin, func(), error)
	Relaunch bool

	AdaptConfigure func(k skillKind, h configureHost) skillKind
	SelfEnables    func(settings map[string]string) bool
	OnConfigured   func(sc *skillCfgControl, lc *launchConfig, creds *credentials, out *strings.Builder)

	Connector      bool
	Forget         func(cfgDir, dataDir string) []string
	ConfigSecrets  func(cfgDir string) []string
	DataSecrets    func(dataDir string) []string
	ConfigFiles    func(cfgDir string) []string
	PointedSecrets func(pf *pluginFlags, settings map[string]string) []string
	External       func(settings map[string]string) map[string]string
	Keys           []keySpec

	Doctor []doctorCheck

	CLI []*cliCommand

	Events *pluginreg.Events
}

func (d *pluginDescriptor) PluginID() string { return d.ID }

func (d *pluginDescriptor) ToolNames() []string {
	if d.Tools == nil {
		return nil
	}
	specs := d.Tools()
	names := make([]string, len(specs))
	for i, s := range specs {
		names[i] = s.Name
	}
	return names
}

func (d *pluginDescriptor) ActionCategories() map[string]string { return d.Actions }

func (d *pluginDescriptor) PluginEvents() *pluginreg.Events { return d.Events }

type pluginEnv struct {
	c       *commonFlags
	pf      *pluginFlags
	confirm func(context.Context, string, string) bool
	log     *slog.Logger
	router  *model.Router

	wiki      *wikiLive
	readCheck func(path string, opened fs.FileInfo) error
	saveCheck func(path string, opened fs.FileInfo) error
}

type savedConfig struct {
	settings map[string]string
	secret   func(field string) string
	set      map[string]bool
}

func (s savedConfig) get(key string) string { return s.settings[key] }

func (e *pluginEnv) gateAllow(flag bool) bool {
	if e.confirm != nil {
		return false
	}
	return flag
}

var hostToolLabels = []string{"memory", "recall", "skills", "orchestrator", "team", "cron", "connectors", "ui", "script", "fleet", "mcp:*", "peer:*"}

var (
	pluginsOnce sync.Once
	pluginsReg  *pluginreg.Registry[*pluginDescriptor]
)

func plugins() *pluginreg.Registry[*pluginDescriptor] {
	pluginsOnce.Do(func() {
		pluginsReg = pluginreg.MustNew(pluginreg.Rules{Categories: catOrder, Reserved: hostToolLabels},
			sqlPlugin(), wikiPlugin(), webPlugin(), gsuitePlugin(), atlassianPlugin(), githubPlugin(),
			xPlugin(), imessagePlugin(), discordPlugin(), telegramPlugin(), osPlugin(), simplefinPlugin(),
			onepasswordPlugin(), desktopPlugin(),
		)
	})
	return pluginsReg
}

func setupPlugins() []*pluginDescriptor {
	var out []*pluginDescriptor
	for _, d := range plugins().All() {
		if d.SetupOrder > 0 && d.Configure != nil {
			out = append(out, d)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].SetupOrder < out[j].SetupOrder })
	return out
}

func setupOnlyKinds() map[string]skillKind {
	out := map[string]skillKind{}
	for _, d := range plugins().All() {
		if d.SetupOnly && d.Configure != nil {
			out[d.ID] = d.Configure()
		}
	}
	return out
}

func activatorFor(ctx context.Context, d *pluginDescriptor, e *pluginEnv) func() (plugin, func(), error) {
	activate := d.Activate
	if activate == nil {
		activate = func(ctx context.Context, e *pluginEnv) (plugin, func(), error) { return relaunchFromConfig(ctx, d, e) }
	}
	return func() (plugin, func(), error) {
		p, cleanup, err := activate(ctx, e)
		d.logStart(ctx, err)
		return p, cleanup, err
	}
}

func relaunchFromConfig(ctx context.Context, d *pluginDescriptor, e *pluginEnv) (plugin, func(), error) {
	lc, err := loadLaunchConfig(e.c.cfgDir)
	if err != nil {
		return nil, nil, fmt.Errorf("%s plugin: load config: %w", d.ID, err)
	}
	re := *e
	if sc := lc.Skills[d.ID]; sc != nil && d.ApplyConfig != nil && !launchFlagsSet(d, e.c.flagSet()) {
		if !sc.Enabled {
			return nil, nil, fmt.Errorf("%s plugin: %w yet - it's turned off in config.json; turn it on in `tenant setup`", d.ID, errNotConfigured)
		}
		re.pf = &pluginFlags{}
		id := d.ID
		d.ApplyConfig(re.pf, savedConfig{settings: sc.Settings, secret: func(field string) string {
			return resolveSecretWith(e.c.credentialsLoader(), e.c.cfgDir, skillSecretID(id, field), authCfg{Stored: true})
		}})
		if d.ExpandPaths != nil {
			d.ExpandPaths(re.pf)
		}
	}
	built, cleanup, err := d.Launch(ctx, &re)
	if err != nil {
		return nil, nil, err
	}
	if len(built) != 1 {
		if cleanup != nil {
			cleanup()
		}
		return nil, nil, fmt.Errorf("%s plugin: %w yet - %s", d.ID, errNotConfigured, d.StubHint)
	}
	return built[0], cleanup, nil
}

func launchFlagsSet(d *pluginDescriptor, set map[string]bool) bool {
	if d.Flags == nil || len(set) == 0 {
		return false
	}
	fs := flag.NewFlagSet(d.ID, flag.ContinueOnError)
	d.Flags(fs)
	found := false
	fs.VisitAll(func(f *flag.Flag) { found = found || set[f.Name] })
	return found
}

func registerPluginStubs(ctx context.Context, mux *toolMux, e *pluginEnv) {
	for _, d := range plugins().All() {
		if d.PerAgent || d.StubHint == "" || mux.HasPlugin(d.ID) {
			continue
		}
		mux.Add(d.ID, stubPlugin{Specs: d.Tools(), Hint: d.StubHint})
		mux.SetEnabled(d.ID, false)
		if d.Activate != nil || d.Relaunch {
			mux.RegisterActivator(d.ID, activatorFor(ctx, d, e))
		}
	}
}

func init() {
	for _, d := range plugins().All() {
		if d.Configure != nil && !d.SetupOnly {
			skillKinds[d.ID] = d.Configure()
		}
	}
}

func pluginCommands() []*cliCommand {
	var out []*cliCommand
	for _, d := range plugins().All() {
		out = append(out, d.CLI...)
	}
	return out
}

func pluginDoctorChecks() []doctorCheck {
	var out []doctorCheck
	for _, d := range plugins().All() {
		out = append(out, d.Doctor...)
	}
	return out
}

func launchPlugins(ctx context.Context, mux *toolMux, e *pluginEnv) error {
	ensureExecProfiles(e)
	for _, d := range plugins().All() {
		if d.Launch == nil {
			continue
		}
		built, cleanup, err := d.Launch(ctx, e)
		if err != nil || len(built) > 0 {
			d.logStart(ctx, err)
		}
		if err != nil {
			return err
		}
		for _, p := range built {
			mux.Add(d.ID, p)
		}
		if (d.Activate != nil || d.Relaunch) && len(built) == 1 {
			mux.AdoptLaunched(d.ID, activatorFor(ctx, d, e), cleanup)
		} else {
			mux.AddCleanup(cleanup)
		}
		if len(built) > 0 && d.On != nil && !d.On(e.pf) {
			mux.SetEnabled(d.ID, false)
		}
	}
	return nil
}

func expandPluginPaths(pf *pluginFlags) {
	for _, d := range plugins().All() {
		if d.ExpandPaths != nil {
			d.ExpandPaths(pf)
		}
	}
}

func pluginConfigSecrets(cfgDir string) []string {
	var out []string
	for _, d := range plugins().All() {
		if d.ConfigSecrets != nil {
			out = append(out, d.ConfigSecrets(cfgDir)...)
		}
	}
	return out
}

func pluginConfigFiles(cfgDir string) []string {
	var out []string
	for _, d := range plugins().All() {
		if d.ConfigFiles != nil {
			out = append(out, d.ConfigFiles(cfgDir)...)
		}
	}
	return out
}

func pluginDataSecrets(dataDir string) []string {
	var out []string
	for _, d := range plugins().All() {
		if d.DataSecrets != nil {
			out = append(out, d.DataSecrets(dataDir)...)
		}
	}
	return out
}

func pluginSecretName(list func(dir string) []string, name string) bool {
	const dir = "dir"
	for _, p := range list(dir) {
		if filepath.Dir(p) == dir && filepath.Base(p) == name {
			return true
		}
	}
	return false
}

type configureHost struct {
	cfgDir     string
	mcpConnect atlassianMCPConnector
}
