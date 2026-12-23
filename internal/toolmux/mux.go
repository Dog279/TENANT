package toolmux

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"tenant/internal/agent"
	"tenant/internal/control"
	"tenant/internal/memory/cosine"
	"tenant/internal/model"
	"tenant/internal/peering"
	"tenant/internal/plugins/mcpremote"
	"tenant/internal/procprotect"
)

type Plugin interface {
	agent.ToolDispatcher
	Tools() []model.ToolSpec
}

type toolEntry struct {
	spec    model.ToolSpec
	owner   agent.ToolDispatcher
	Plugin  string
	enabled bool
}

type Mux struct {
	mu             sync.RWMutex
	order          []string
	byName         map[string]*toolEntry
	pinned         map[string]bool
	activators     map[string]func() (Plugin, func(), error)
	activated      map[string]bool
	lazyCleanup    map[string]func()
	cleanups       []func()
	mcpDeps        MCPDeps
	mcpServers     map[string]string
	mcpTrust       map[string]string
	peerDisp       map[string]Plugin
	baseDesc       map[string]string
	fedMu          sync.Mutex
	fedStats       map[string]*peerFedStat
	onChange       func(map[string]bool)
	onToggle       func(label, target string, on bool, tools int)
	onToolsChanged func()

	stats *Stats

	savedStates map[string]bool

	bgMu     sync.Mutex
	bg       sync.WaitGroup
	bgStops  map[*context.CancelFunc]bool
	bgClosed bool

	embedder            model.Embedder
	embedderFingerprint string
	toolEmbeddings      map[string][]float32

	lastRank rankStatus
}

type rankStatus struct {
	ranked   bool
	surfaced int
	catalog  int
	reason   string
}

const RankActivateThreshold = 20

const rankMinKeepFloor = 12

const rankDropFraction = 4

const peerKnowledgeBoost = 0.25

var coreToolNames = map[string]bool{
	"os_read_file":  true,
	"os_write_file": true,
	"os_edit_file":  true,
	"os_list_dir":   true,
	"os_exec":       true,
	"os_process":    true,
	"memory_search": true,
	"memory_recall": true,
	"wiki_search":   true,
	"gmail_search":  true,
	"gmail_read":    true,
}

func (m *Mux) SetOnChange(fn func(map[string]bool)) {
	m.mu.Lock()
	m.onChange = fn
	m.mu.Unlock()
}

func (m *Mux) SetOnToggle(fn func(label, target string, on bool, tools int)) {
	m.mu.Lock()
	m.onToggle = fn
	m.mu.Unlock()
}

func (m *Mux) enabledSnapshot() map[string]bool {
	out := make(map[string]bool, len(m.order)+len(m.savedStates))
	for n, v := range m.savedStates {
		out[n] = v
	}
	for _, n := range m.order {
		out[n] = m.byName[n].enabled
	}
	return out
}

var ErrNotConfigured = errors.New("not configured")

func (m *Mux) Restore(saved map[string]bool) []string {
	if len(saved) == 0 {
		return nil
	}
	m.mu.Lock()
	m.savedStates = make(map[string]bool, len(saved))
	for n, v := range saved {
		m.savedStates[n] = v
	}
	m.mu.Unlock()
	names := make([]string, 0, len(saved))
	for n := range saved {
		names = append(names, n)
	}
	sort.Strings(names)
	var notes []string
	applied := 0
	failedPlugins := map[string]bool{}
	for _, n := range names {
		m.mu.RLock()
		e, ok := m.byName[n]
		m.mu.RUnlock()
		if !ok {
			continue
		}
		if saved[n] && e.Plugin != "" && failedPlugins[e.Plugin] {
			continue
		}
		if _, _, err := m.SetEnabled(n, saved[n]); err != nil {
			if e.Plugin != "" {
				failedPlugins[e.Plugin] = true
			}
			if errors.Is(err, ErrNotConfigured) {
				continue
			}
			if e.Plugin != "" {
				notes = append(notes, fmt.Sprintf("could not restore %s tools: %v", e.Plugin, err))
			} else {
				notes = append(notes, fmt.Sprintf("could not restore %s: %v", n, err))
			}
			continue
		}
		applied++
	}
	if applied > 0 {
		notes = append([]string{fmt.Sprintf("restored %d tool state(s)", applied)}, notes...)
	}
	return notes
}

func New() *Mux {
	return &Mux{
		byName:     map[string]*toolEntry{},
		peerDisp:   map[string]Plugin{},
		baseDesc:   map[string]string{},
		activators: map[string]func() (Plugin, func(), error){},
		activated:  map[string]bool{},
		mcpServers: map[string]string{},
		mcpTrust:   map[string]string{},
	}
}

type MCPDeps struct {
	Ctx              context.Context
	Callback         string
	OpenBrowser      func(string) error
	TrustAnnotations bool
	AllowWrite       bool
	Confirm          func(context.Context, string, string) bool
	Rule             func(action string) string
	Locked           func(ctx context.Context, action string) bool
	CacheDir         string
	Log              *slog.Logger
	Trust            map[string]string
	onAuthChange     func(label, url string, needsReauth bool, err string)
}

func (m *Mux) SetMCPDeps(d MCPDeps) {
	m.mu.Lock()
	d.onAuthChange = m.mcpDeps.onAuthChange
	m.mcpDeps = d
	m.mu.Unlock()
}

func (m *Mux) MCPConfirm() func(context.Context, string, string) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.mcpDeps.Confirm
}

type ServerStatus struct {
	Label       string
	URL         string
	Enabled     bool
	ToolCount   int
	Trust       string
	NeedsReauth bool
	AuthErr     string
	AuthSince   time.Time
	Held        []string
	HeldUnasked []string
	HeldDetail  map[string]string
	HeldMarks   map[string]string
}

func (m *Mux) RegisterMCPRemote(url string) string {
	label := m.labelFor(url)
	if m.HasPlugin(label) {
		return label
	}
	d := m.mcpDeps
	m.Add(label, Stub{Hint: "`/enable " + label + "` connects to " + url + " and opens a browser to authorize"})
	m.SetEnabled(label, false)
	m.RegisterActivator(label, func() (Plugin, func(), error) {
		return mcpremote.Open(d.Ctx, mcpremote.Config{
			ServerURL:    url,
			Label:        label,
			CallbackAddr: d.Callback,
			OpenBrowser:  d.OpenBrowser,
			CacheDir:     d.CacheDir,
			Interactive:  true,
			OnAuthChange: func(needs bool, err string) { m.fireMCPAuthChange(label, url, needs, err) },
		}, d.TrustAnnotations, mcpremote.Policy{
			AllowWrite: d.AllowWrite,
			Confirm:    d.Confirm,
			Rule:       d.Rule,
			Locked:     d.Locked,
		})
	})
	m.mu.Lock()
	m.mcpServers[label] = url
	if t, ok := mcpremote.ParseTrust(d.Trust[url]); ok && t != mcpremote.TrustAsk {
		m.mcpTrust[label] = t
	}
	m.mu.Unlock()
	return label
}

type StdioOpener func(ctx context.Context, trustAnnotations bool, policy mcpremote.Policy) (Plugin, func(), error)

func (m *Mux) RegisterMCPStdio(name, hint string, open StdioOpener) (string, error) {
	label, key := "mcp:"+name, "stdio:"+name
	m.mu.RLock()
	holder, taken := m.mcpServers[label]
	m.mu.RUnlock()
	if taken {
		if holder == key {
			return label, nil
		}
		return "", fmt.Errorf("toolmux: connector label %s is already %s", label, holder)
	}
	if m.HasPlugin(label) {
		return "", fmt.Errorf("toolmux: %s is already a plugin", label)
	}
	d := m.mcpDeps
	m.Add(label, Stub{Hint: hint})
	m.SetEnabled(label, false)
	m.RegisterActivator(label, func() (Plugin, func(), error) {
		return open(d.Ctx, d.TrustAnnotations, mcpremote.Policy{AllowWrite: d.AllowWrite, Confirm: d.Confirm, Rule: d.Rule, Locked: d.Locked})
	})
	m.mu.Lock()
	m.mcpServers[label] = key
	if t, ok := mcpremote.ParseTrust(d.Trust[key]); ok && t != mcpremote.TrustAsk {
		m.mcpTrust[label] = t
	}
	m.mu.Unlock()
	return label, nil
}

func (m *Mux) StartMCPStdioSilently(label string, open StdioOpener) {
	d := m.mcpDeps
	parent := d.Ctx
	if parent == nil {
		parent = context.Background()
	}
	m.bgMu.Lock()
	if m.bgClosed {
		m.bgMu.Unlock()
		return
	}
	ctx, cancel := context.WithCancel(parent)
	if m.bgStops == nil {
		m.bgStops = map[*context.CancelFunc]bool{}
	}
	m.bgStops[&cancel] = true
	m.bg.Add(1)
	m.bgMu.Unlock()
	defer m.bg.Done()
	disp, cleanup, err := open(ctx, d.TrustAnnotations, mcpremote.Policy{AllowWrite: d.AllowWrite, Confirm: d.Confirm, Rule: d.Rule, Locked: d.Locked})
	m.bgMu.Lock()
	defer m.bgMu.Unlock()
	delete(m.bgStops, &cancel)
	if err != nil {
		cancel()
		return
	}
	if m.bgClosed {
		if cleanup != nil {
			cleanup()
		}
		return
	}
	m.adoptLiveMCP(label, disp, cleanup)
}

func (m *Mux) labelFor(url string) string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for label, u := range m.mcpServers {
		if mcpremote.NormalAddress(u) == mcpremote.NormalAddress(url) {
			return label
		}
	}
	base := MCPLabel(url)
	if u, taken := m.mcpServers[base]; !taken || u == url {
		return base
	}
	s := strings.TrimPrefix(strings.TrimPrefix(url, "https://"), "http://")
	path := ""
	if i := strings.IndexByte(s, '/'); i >= 0 {
		path = strings.TrimRight(s[i:], "/")
	}
	label := base + path
	for n := 2; ; n++ {
		if u, taken := m.mcpServers[label]; !taken || u == url {
			return label
		}
		label = fmt.Sprintf("%s%s#%d", base, path, n)
	}
}

func (m *Mux) MCPTrust(label string) string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if t := m.mcpTrust[label]; t != "" {
		return t
	}
	return mcpremote.TrustAsk
}

func (m *Mux) SetMCPTrust(label, mode string) error {
	t, ok := mcpremote.ParseTrust(mode)
	if !ok {
		return fmt.Errorf("trust must be ask | allow | deny")
	}
	m.mu.Lock()
	if _, known := m.mcpServers[label]; !known {
		m.mu.Unlock()
		return fmt.Errorf("no remote MCP server labeled %q", label)
	}
	if t == mcpremote.TrustAsk {
		delete(m.mcpTrust, label)
	} else {
		m.mcpTrust[label] = t
	}
	m.applyTrustLocked(label)
	activated := m.activated[label]
	m.mu.Unlock()
	if activated {
		_, _, _ = m.setEnabled(label, t != mcpremote.TrustDeny, false)
	}
	return nil
}

func (m *Mux) applyTrustLocked(label string) {
	mode := m.mcpTrust[label]
	if mode == "" {
		mode = mcpremote.TrustAsk
	}
	for _, n := range m.order {
		e := m.byName[n]
		if e == nil || e.Plugin != label {
			continue
		}
		if tp, ok := e.owner.(interface{ SetTrust(string) }); ok {
			tp.SetTrust(mode)
		}
	}
}

func (m *Mux) ReconnectMCPSilently(url string) {
	label := m.labelFor(url)
	d := m.mcpDeps
	dialCtx, cancel := context.WithTimeout(d.Ctx, 30*time.Second)
	defer cancel()
	disp, cleanup, err := mcpremote.Open(dialCtx, mcpremote.Config{
		ServerURL:    url,
		Label:        label,
		CallbackAddr: d.Callback,
		CacheDir:     d.CacheDir,
		Interactive:  false,
		OnAuthChange: func(needs bool, err string) { m.fireMCPAuthChange(label, url, needs, err) },
	}, d.TrustAnnotations, mcpremote.Policy{
		AllowWrite: d.AllowWrite,
		Confirm:    d.Confirm,
		Rule:       d.Rule,
		Locked:     d.Locked,
	})
	if err != nil {
		return
	}
	m.adoptLiveMCP(label, disp, cleanup)
}

func (m *Mux) adoptLiveMCP(label string, p Plugin, cleanup func()) {
	var notify func()
	defer func() {
		if notify != nil {
			notify()
		}
	}()
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.activated[label] {
		if cleanup != nil {
			go cleanup()
		}
		return
	}
	added := false
	for _, spec := range p.Tools() {
		if _, exists := m.byName[spec.Name]; exists {
			continue
		}
		m.order = append(m.order, spec.Name)
		enabled := true
		if v, ok := m.savedStates[spec.Name]; ok {
			enabled = v
		}
		if m.mcpTrust[label] == mcpremote.TrustDeny {
			enabled = false
		}
		m.byName[spec.Name] = &toolEntry{spec: spec, owner: p, Plugin: label, enabled: enabled}
		added = true
	}
	m.applyTrustLocked(label)
	m.watchToolsLocked(label, p)
	if added {
		notify = m.onToolsChanged
		m.toolEmbeddings = nil
	}
	m.activated[label] = true
	m.setLazyCleanupLocked(label, cleanup)
}

func (m *Mux) ReconnectPeersSilently(cfgDir string) {
	store, err := peering.LoadStore(cfgDir)
	if err != nil {
		PeersUnreadable.Log(m.mcpDeps.Ctx, "err", err)
		return
	}
	for _, peer := range store.List() {
		if !peer.Dial || peer.URL == "" || peer.Token == "" {
			continue
		}
		go func(p *peering.Peer) {
			if m.hasPeer(p.Name) {
				return
			}
			label := "peer:" + p.Name
			d := m.mcpDeps
			dialCtx, cancel := context.WithTimeout(d.Ctx, 30*time.Second)
			defer cancel()
			disp, cleanup, derr := mcpremote.OpenStatic(dialCtx, mcpremote.StaticConfig{
				ServerURL:   p.URL,
				Token:       p.Token,
				Label:       label,
				TLS:         peering.PinnedTLSClientConfig(p.Fingerprint),
				UngateTools: PeerFederationTools,
			}, mcpremote.Policy{Confirm: d.Confirm, Rule: d.Rule, Locked: d.Locked})
			if derr != nil {
				PeerReconnectFailed.Log(d.Ctx, "peer", p.Name, "err", derr)
				return
			}
			m.adoptPeer(p.Name, disp, cleanup)
		}(peer)
	}
}

func (m *Mux) AddRemoteMCP(url string) (label string, toolCount int, err error) {
	label = m.labelFor(url)
	already := m.HasPlugin(label)
	m.RegisterMCPRemote(url)
	n, _, aerr := m.SetEnabled(label, true)
	if aerr != nil {
		if !already {
			m.ForgetPlugin(label)
		}
		return label, 0, aerr
	}
	return label, n, nil
}

type mcpHolder interface {
	Held() []string
	HeldUnasked() []string
	HeldDetail() (text, marks map[string]string)
	Confirm(names ...string) ([]string, error)
}

func (m *Mux) mcpHolderLocked(label string) mcpHolder {
	for _, n := range m.order {
		if e := m.byName[n]; e != nil && e.Plugin == label {
			if h, ok := e.owner.(mcpHolder); ok {
				return h
			}
		}
	}
	return nil
}

func (m *Mux) ConfirmMCPTools(label string, names ...string) ([]string, error) {
	m.mu.RLock()
	_, known := m.mcpServers[label]
	h := m.mcpHolderLocked(label)
	m.mu.RUnlock()
	if !known {
		return nil, fmt.Errorf("no MCP server labeled %q", label)
	}
	if h == nil {
		return nil, fmt.Errorf("%s is not connected: connect it first (/enable %s)", label, label)
	}
	return h.Confirm(names...)
}

func (m *Mux) ForgetPlugin(label string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	kept := m.order[:0]
	for _, n := range m.order {
		if e := m.byName[n]; e != nil && e.Plugin == label {
			delete(m.byName, n)
			continue
		}
		kept = append(kept, n)
	}
	m.order = kept
	delete(m.activators, label)
	delete(m.activated, label)
	delete(m.mcpServers, label)
	delete(m.mcpTrust, label)
}

func (m *Mux) RemoteMCPList() []ServerStatus {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]ServerStatus, 0, len(m.mcpServers))
	for label, url := range m.mcpServers {
		st := ServerStatus{Label: label, URL: url, Trust: m.mcpTrust[label]}
		if st.Trust == "" {
			st.Trust = mcpremote.TrustAsk
		}
		if h := m.mcpHolderLocked(label); h != nil {
			st.Held, st.HeldUnasked = h.Held(), h.HeldUnasked()
		}
		for _, n := range m.order {
			if e := m.byName[n]; e != nil && e.Plugin == label {
				st.ToolCount++
				if e.enabled {
					st.Enabled = true
				}
				if !st.NeedsReauth {
					if hp, ok := e.owner.(interface{ AuthHealth() mcpremote.Health }); ok {
						if h := hp.AuthHealth(); h.NeedsReauth {
							st.NeedsReauth, st.AuthErr, st.AuthSince = true, h.Err, h.Since
						}
					}
				}
			}
		}
		out = append(out, st)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Label < out[j].Label })
	return out
}

func (m *Mux) RemoteMCPListWithHeld() []ServerStatus {
	out := m.RemoteMCPList()
	for i := range out {
		st := &out[i]
		if len(st.Held) == 0 {
			continue
		}
		m.mu.RLock()
		h := m.mcpHolderLocked(st.Label)
		m.mu.RUnlock()
		if h != nil {
			st.HeldDetail, st.HeldMarks = h.HeldDetail()
			st.Held = slices.Sorted(maps.Keys(st.HeldDetail))
		}
	}
	return out
}

func (m *Mux) RemoteMCPAuthProblems() []ServerStatus {
	var out []ServerStatus
	for _, s := range m.RemoteMCPList() {
		if s.NeedsReauth {
			out = append(out, s)
		}
	}
	return out
}

func (m *Mux) SetMCPAuthNotifier(fn func(label, url string, needsReauth bool, err string)) {
	m.mu.Lock()
	m.mcpDeps.onAuthChange = fn
	m.mu.Unlock()
}

func (m *Mux) fireMCPAuthChange(label, url string, needsReauth bool, err string) {
	m.mu.RLock()
	fn := m.mcpDeps.onAuthChange
	m.mu.RUnlock()
	if fn != nil {
		fn(label, url, needsReauth, err)
	}
}

func (m *Mux) AddCleanup(fn func()) {
	if fn == nil {
		return
	}
	m.mu.Lock()
	m.cleanups = append(m.cleanups, fn)
	m.mu.Unlock()
}

func (m *Mux) Close() {
	m.bgMu.Lock()
	m.bgClosed = true
	for stop := range m.bgStops {
		(*stop)()
	}
	m.bgStops = nil
	m.bgMu.Unlock()
	m.bg.Wait()
	m.mu.Lock()
	cs := m.cleanups
	m.cleanups = nil
	for label, c := range m.lazyCleanup {
		if c != nil {
			cs = append(cs, c)
		}
		delete(m.lazyCleanup, label)
	}
	m.mu.Unlock()
	for i := len(cs) - 1; i >= 0; i-- {
		cs[i]()
	}
}

func (m *Mux) AdoptLaunched(label string, fn func() (Plugin, func(), error), cleanup func()) {
	m.mu.Lock()
	m.activators[label] = fn
	m.activated[label] = true
	m.setLazyCleanupLocked(label, cleanup)
	m.mu.Unlock()
}

func (m *Mux) setLazyCleanupLocked(label string, c func()) {
	if m.lazyCleanup == nil {
		m.lazyCleanup = map[string]func(){}
	}
	m.lazyCleanup[label] = c
}

func (m *Mux) deactivateLocked(label string) func() {
	if _, ok := m.activators[label]; !ok || !m.activated[label] {
		return nil
	}
	delete(m.activated, label)
	c := m.lazyCleanup[label]
	delete(m.lazyCleanup, label)
	if c == nil {
		c = func() {}
	}
	return c
}

func (m *Mux) RegisterActivator(label string, fn func() (Plugin, func(), error)) {
	m.mu.Lock()
	m.activators[label] = fn
	m.mu.Unlock()
}

func (m *Mux) Add(label string, p Plugin) {
	m.mu.Lock()
	defer m.mu.Unlock()
	added := false
	for _, sp := range p.Tools() {
		if _, dup := m.byName[sp.Name]; dup {
			continue
		}
		enabled := true
		if v, ok := m.savedStates[sp.Name]; ok {
			enabled = v
		}
		m.byName[sp.Name] = &toolEntry{spec: sp, owner: p, Plugin: label, enabled: enabled}
		m.order = append(m.order, sp.Name)
		added = true
	}
	if added {
		m.toolEmbeddings = nil
	}
}

func (m *Mux) Owner(name string) (agent.ToolDispatcher, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	e, ok := m.byName[name]
	if !ok {
		return nil, false
	}
	return e.owner, true
}

func (m *Mux) Get(name string) (model.ToolSpec, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	e, ok := m.byName[name]
	if !ok || !e.enabled {
		return model.ToolSpec{}, false
	}
	return e.spec, true
}

func (m *Mux) Search(ctx context.Context, queryEmb []float32, maxTools int) ([]model.ToolSpec, error) {
	m.mu.RLock()
	catalogSize := len(m.order)
	haveEmbedder := m.embedder != nil
	haveCache := len(m.toolEmbeddings) > 0
	m.mu.RUnlock()

	fallback := func(reason string) ([]model.ToolSpec, error) {
		out := m.searchAll()
		m.recordRank(false, len(out), len(out), reason)
		return out, nil
	}

	switch {
	case catalogSize < RankActivateThreshold:
		return fallback(fmt.Sprintf("catalog below ranking threshold (%d<%d tools)", catalogSize, RankActivateThreshold))
	case queryEmb == nil:
		return fallback("no query embedding this turn (retrieval degraded — check the embedder)")
	case !haveEmbedder:
		return fallback("no embedder installed for tool ranking on this agent")
	}
	if !haveCache {
		m.PrecomputeEmbeddings(ctx)
		m.mu.RLock()
		haveCache = len(m.toolEmbeddings) > 0
		m.mu.RUnlock()
		if !haveCache {
			return fallback("tool-embedding precompute failed (embedder error or dim mismatch)")
		}
	}
	if d := m.cachedEmbDim(); d > 0 && d != len(queryEmb) {
		return fallback(fmt.Sprintf("embedding dim mismatch (query %d-d vs tool cache %d-d) — run /model reload", len(queryEmb), d))
	}
	out := m.searchRanked(queryEmb, maxTools)
	m.recordRank(true, len(out), m.enabledCount(), "")
	return out, nil
}

func (m *Mux) cachedEmbDim() int {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, v := range m.toolEmbeddings {
		return len(v)
	}
	return 0
}

func (m *Mux) recordRank(ranked bool, surfaced, catalog int, reason string) {
	m.mu.Lock()
	m.lastRank = rankStatus{ranked: ranked, surfaced: surfaced, catalog: catalog, reason: reason}
	m.mu.Unlock()
}

func (m *Mux) RankingStatus() (ranked bool, surfaced, catalog int, reason string, ok bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	s := m.lastRank
	return s.ranked, s.surfaced, s.catalog, s.reason, s.catalog > 0 || s.reason != ""
}

func (m *Mux) enabledCount() int {
	m.mu.RLock()
	defer m.mu.RUnlock()
	n := 0
	for _, name := range m.order {
		if e := m.byName[name]; e != nil && e.enabled {
			n++
		}
	}
	return n
}

func (m *Mux) searchAll() []model.ToolSpec {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]model.ToolSpec, 0, len(m.order))
	for _, n := range m.order {
		if e := m.byName[n]; e.enabled {
			out = append(out, e.spec)
		}
	}
	return out
}

func (m *Mux) searchRanked(queryEmb []float32, maxTools int) []model.ToolSpec {
	m.mu.RLock()
	defer m.mu.RUnlock()
	type scored struct {
		spec model.ToolSpec
		sim  float64
	}
	peersConnected := len(m.peerDisp) > 0
	rows := make([]scored, 0, len(m.order))
	for _, n := range m.order {
		e := m.byName[n]
		if !e.enabled {
			continue
		}
		emb := m.toolEmbeddings[n]
		sim := 0.5
		if emb != nil {
			sim = cosine.Similarity(queryEmb, emb)
		}
		if peersConnected && federatableTools[n] != "" {
			sim += peerKnowledgeBoost
		}
		rows = append(rows, scored{spec: e.spec, sim: sim})
	}
	sort.SliceStable(rows, func(a, b int) bool {
		if rows[a].sim != rows[b].sim {
			return rows[a].sim > rows[b].sim
		}
		return rows[a].spec.Name < rows[b].spec.Name
	})

	keep := rankMinKeepFloor
	if drop := len(rows) / rankDropFraction; len(rows)-drop > keep {
		keep = len(rows) - drop
	}
	if maxTools > 0 {
		ceiling := maxTools
		if ceiling < rankMinKeepFloor {
			ceiling = rankMinKeepFloor
		}
		if ceiling < keep {
			keep = ceiling
		}
	}
	if keep > len(rows) {
		keep = len(rows)
	}

	out := make([]model.ToolSpec, 0, keep+len(coreToolNames))
	chosen := make(map[string]bool, keep+len(coreToolNames))
	for i := 0; i < keep; i++ {
		out = append(out, rows[i].spec)
		chosen[rows[i].spec.Name] = true
	}
	for _, r := range rows {
		if chosen[r.spec.Name] || !m.alwaysOn(r.spec.Name) {
			continue
		}
		out = append(out, r.spec)
		chosen[r.spec.Name] = true
	}
	return out
}

func (m *Mux) SetEmbedder(fingerprint string, e model.Embedder) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if fingerprint != m.embedderFingerprint || e == nil {
		m.toolEmbeddings = nil
	}
	m.embedderFingerprint = fingerprint
	m.embedder = e
}

func (m *Mux) PrecomputeEmbeddings(ctx context.Context) {
	m.mu.RLock()
	emb := m.embedder
	if emb == nil || len(m.order) == 0 {
		m.mu.RUnlock()
		return
	}
	names := make([]string, 0, len(m.order))
	descs := make([]string, 0, len(m.order))
	for _, n := range m.order {
		e := m.byName[n]
		names = append(names, n)
		descs = append(descs, e.spec.Description)
	}
	m.mu.RUnlock()

	vecs, err := emb.Embed(ctx, descs)
	if err != nil || len(vecs) != len(names) {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.toolEmbeddings != nil {
		return
	}
	m.toolEmbeddings = make(map[string][]float32, len(names))
	for i, n := range names {
		m.toolEmbeddings[n] = vecs[i]
	}
}

func (m *Mux) Pin(names ...string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.pinned == nil {
		m.pinned = map[string]bool{}
	}
	for _, n := range names {
		m.pinned[n] = true
	}
}

func (m *Mux) alwaysOn(name string) bool {
	return coreToolNames[name] || m.pinned[name]
}

func (m *Mux) CoreTools() []model.ToolSpec {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var out []model.ToolSpec
	for _, n := range m.order {
		if e := m.byName[n]; e.enabled && m.alwaysOn(n) {
			out = append(out, e.spec)
		}
	}
	return out
}

func (m *Mux) All() []model.ToolSpec {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]model.ToolSpec, 0, len(m.order))
	for _, n := range m.order {
		if e := m.byName[n]; e.enabled {
			out = append(out, e.spec)
		}
	}
	return out
}

func (m *Mux) Refuses(ctx context.Context, call model.ToolCall) (words string, refused bool) {
	m.mu.RLock()
	e, ok := m.byName[call.Name]
	var owner agent.ToolDispatcher
	if ok && e.enabled {
		owner = e.owner
	}
	m.mu.RUnlock()
	r, ok := owner.(agent.ToolRefuser)
	if !ok {
		return "", false
	}
	procprotect.Ordinary(func() { words, refused = r.Refuses(ctx, call) })
	return words, refused
}

func (m *Mux) Dispatch(ctx context.Context, call model.ToolCall) (string, bool, error) {
	m.mu.RLock()
	e, ok := m.byName[call.Name]
	counterpart, peers := m.peersForFederation(call.Name)
	st := m.stats
	readCounterpart, readPeers := m.peersForReadFallback(call.Name)
	m.mu.RUnlock()
	if !ok {
		return "unknown tool: " + call.Name, true, nil
	}
	if !e.enabled {
		st.record(call.Name, statDisabled)
		return "tool " + call.Name + " is disabled (/enable " + call.Name + ")", true, nil
	}
	var out string
	var isErr bool
	var err error
	procprotect.Ordinary(func() { out, isErr, err = e.owner.Dispatch(ctx, call) })
	if err == nil && !isErr && len(peers) > 0 {
		out = m.federate(ctx, out, counterpart, call.Arguments, peers)
	}
	if err == nil && isErr && len(readPeers) > 0 {
		if peerOut, found := m.peerReadFallback(ctx, readCounterpart, call.Arguments, readPeers); found {
			st.record(call.Name, statOK)
			return peerOut, false, nil
		}
	}
	outcome := classifyDispatch(out, isErr, err)
	st.record(call.Name, outcome)
	if outcome != statOK {
		msg := out
		if err != nil {
			msg = err.Error()
		}
		st.noteError(call.Name, msg)
	}
	return out, isErr, err
}

func (m *Mux) EnableStats(s *Stats) {
	m.mu.Lock()
	m.stats = s
	m.mu.Unlock()
}

func (m *Mux) ToolList() []control.ToolInfo {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]control.ToolInfo, 0, len(m.order))
	for _, n := range m.order {
		e := m.byName[n]
		out = append(out, control.ToolInfo{Name: n, Plugin: e.Plugin, Enabled: e.enabled, Gated: e.spec.Gated, Gate: e.spec.Gate})
	}
	return out
}

func (m *Mux) HasPlugin(label string) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, e := range m.byName {
		if e.Plugin == label {
			return true
		}
	}
	return false
}

type Stub struct {
	Specs []model.ToolSpec
	Hint  string
}

func (s Stub) Tools() []model.ToolSpec { return s.Specs }
func (s Stub) Dispatch(context.Context, model.ToolCall) (string, bool, error) {
	return "this plugin is not configured — " + s.Hint, true, nil
}

func (m *Mux) SetPluginEnabled(label string, on bool) (int, string, error) {
	if on {
		if err := m.maybeActivate(label); err != nil {
			return 0, "", err
		}
	}
	m.mu.Lock()
	n := 0
	for _, e := range m.byName {
		if e.Plugin == label {
			e.enabled = on
			n++
		}
	}
	var drop func()
	if !on {
		drop = m.deactivateLocked(label)
	}
	var snap map[string]bool
	if n > 0 && m.onChange != nil {
		snap = m.enabledSnapshot()
	}
	toggle := m.onToggle
	m.mu.Unlock()
	if drop != nil {
		drop()
	}
	if snap != nil {
		m.onChange(snap)
		if toggle != nil {
			toggle(label, label, on, n)
		}
	}
	scope := ""
	if n > 0 {
		scope = "plugin"
	}
	return n, scope, nil
}

func (m *Mux) Plugins() []string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	seen := map[string]bool{}
	out := make([]string, 0, 8)
	for _, e := range m.byName {
		if e.Plugin == "" || seen[e.Plugin] {
			continue
		}
		seen[e.Plugin] = true
		out = append(out, e.Plugin)
	}
	sort.Strings(out)
	return out
}

func (m *Mux) SetEnabled(target string, on bool) (int, string, error) {
	return m.setEnabled(target, on, true)
}

func (m *Mux) setEnabled(target string, on, teardown bool) (int, string, error) {
	if on {
		if err := m.maybeActivate(target); err != nil {
			return 0, "", err
		}
	}
	m.mu.Lock()
	n, scope, label := 0, "", target
	if m.savedStates == nil {
		m.savedStates = map[string]bool{}
	}
	if e, ok := m.byName[target]; ok {
		e.enabled = on
		m.savedStates[target] = on
		n, scope, label = 1, "tool", e.Plugin
	} else {
		for name, e := range m.byName {
			if e.Plugin == target {
				e.enabled = on
				m.savedStates[name] = on
				n++
			}
		}
		if n > 0 {
			scope = "plugin"
		}
	}
	var drop func()
	if scope == "plugin" && !on && teardown {
		drop = m.deactivateLocked(target)
	}
	var snap map[string]bool
	if n > 0 && m.onChange != nil {
		snap = m.enabledSnapshot()
	}
	toggle := m.onToggle
	m.mu.Unlock()
	if drop != nil {
		drop()
	}
	if snap != nil {
		m.onChange(snap)
		if toggle != nil {
			toggle(label, target, on, n)
		}
	}
	return n, scope, nil
}

func (m *Mux) maybeActivate(target string) error {
	m.mu.Lock()
	label := target
	if e, ok := m.byName[target]; ok {
		label = e.Plugin
	}
	fn, ok := m.activators[label]
	if !ok || m.activated[label] {
		m.mu.Unlock()
		return nil
	}
	m.mu.Unlock()

	p, cleanup, err := fn()
	if err != nil {
		return err
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	if m.activated[label] {
		if cleanup != nil {
			go cleanup()
		}
		return nil
	}
	live := map[string]model.ToolSpec{}
	for _, spec := range p.Tools() {
		live[spec.Name] = spec
	}
	for _, n := range m.order {
		if e := m.byName[n]; e.Plugin == label {
			e.owner = p
			if spec, ok := live[n]; ok {
				e.spec = spec
				delete(m.baseDesc, n)
				m.toolEmbeddings = nil
			}
		}
	}
	m.refreshFederationDescLocked()
	m.watchToolsLocked(label, p)
	merged := false
	for _, spec := range p.Tools() {
		if _, exists := m.byName[spec.Name]; exists {
			continue
		}
		m.order = append(m.order, spec.Name)
		m.byName[spec.Name] = &toolEntry{spec: spec, owner: p, Plugin: label, enabled: false}
		merged = true
	}
	if merged {
		m.toolEmbeddings = nil
	}
	m.applyTrustLocked(label)
	m.setLazyCleanupLocked(label, cleanup)
	m.activated[label] = true
	return nil
}

func MCPLabel(rawURL string) string {
	s := strings.TrimPrefix(strings.TrimPrefix(rawURL, "https://"), "http://")
	if i := strings.IndexByte(s, '/'); i >= 0 {
		s = s[:i]
	}
	if s == "" {
		s = rawURL
	}
	return "mcp:" + s
}
