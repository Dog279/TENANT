package main

import (
	"context"
	"flag"
	"fmt"
	"hash/fnv"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"tenant/internal/cmdreg"
	"tenant/internal/model"
	"tenant/internal/plugins/osys"
	"tenant/internal/plugins/wiki"
	"time"
)

func wikiPlugin() *pluginDescriptor {
	return &pluginDescriptor{
		ID:     "wiki",
		Events: wiki.Events,
		External: func(settings map[string]string) map[string]string {
			return map[string]string{settings["dir"]: "wiki vault"}
		},
		Flags:       bindWikiFlags,
		On:          func(pf *pluginFlags) bool { return wikiFlagsOf(pf).dir != "" },
		ApplyConfig: applyWikiConfig,
		ExpandPaths: expandWikiPaths,
		Launch:      launchWiki,
		Relaunch:    true,
		Prepare:     prepareWiki,
		Eval:        evalWiki,
		Title:       "Wiki (markdown knowledge base)",
		Version:     1,
		Tools: func() []model.ToolSpec {
			return append(wiki.NewDispatcher(nil).Tools(), (&wikiSaveDispatcher{}).Tools()...)
		},
		Configure: func() skillKind {
			return skillKind{ID: "wiki", Label: "Wiki (markdown knowledge base)", Wired: true, Fields: []skillKindField{
				{Key: "dir", Prompt: "Wiki markdown directory"},
			}}
		},
		SetupOnly:  true,
		SetupOrder: 1,
		Actions:    map[string]string{"wiki_save": catWrite},
		StubHint:   "relaunch with --wiki-dir <dir>",
		Doctor: []doctorCheck{
			{"wiki dir (if configured)", checkWikiDir},
			{"wiki freshness", checkWikiFreshness},
		},
		CLI: []*cliCommand{
			{Names: []string{"wiki"}, Section: "plugins", Run: cmdWiki,
				Summary: "the agent answers from a markdown knowledge base",
				Rows:    []cmdreg.Row{{Syntax: `wiki "<q>" --dir DIR`, Desc: "the agent answers from a markdown knowledge base (read-only)"}}},
		},
	}
}

type wikiFlags struct {
	dir string
}

func wikiFlagsOf(pf *pluginFlags) *wikiFlags { return flagsOf[wikiFlags](pf, "wiki") }

func bindWikiFlags(fs *flag.FlagSet) any {
	f := &wikiFlags{}
	fs.StringVar(&f.dir, "wiki-dir", "", "enable the wiki plugin over this markdown dir")
	return f
}

func applyWikiConfig(pf *pluginFlags, s savedConfig) {
	if f := wikiFlagsOf(pf); !s.set["wiki-dir"] {
		f.dir = firstNonEmpty(f.dir, s.get("dir"))
	}
}

func expandWikiPaths(pf *pluginFlags) { f := wikiFlagsOf(pf); f.dir = expandPath(f.dir) }

func launchWiki(ctx context.Context, e *pluginEnv) ([]plugin, func(), error) {
	f := wikiFlagsOf(e.pf)
	if f.dir == "" {
		return nil, nil, nil
	}
	readCheck, saveCheck := e.readCheck, e.saveCheck
	if readCheck == nil || saveCheck == nil {
		roots := resolveOSRoots(e.pf, e.c.cfgDir, e.c.dataDir, e.c.logsRoot(), e.c.lc)
		readCheck, saveCheck = fileToolReadCheck(roots), fileToolSaveCheck(roots)
	}
	ix, err := buildWikiIndex(ctx, e.c, e.router, f.dir, readCheck)
	if err != nil {
		return nil, nil, err
	}
	e.wiki.set(f.dir, ix)
	return []plugin{wikiTools{wiki.NewDispatcher(ix), newWikiSaveDispatcher(f.dir, ix, e.confirm, saveCheck)}}, ix.Close, nil
}

type wikiTools struct {
	read *wiki.Dispatcher
	save *wikiSaveDispatcher
}

func (w wikiTools) Tools() []model.ToolSpec { return append(w.read.Tools(), w.save.Tools()...) }

func (w wikiTools) Dispatch(ctx context.Context, call model.ToolCall) (string, bool, error) {
	if call.Name == "wiki_save" {
		return w.save.Dispatch(ctx, call)
	}
	return w.read.Dispatch(ctx, call)
}

type wikiLive struct {
	mu  sync.Mutex
	dir string
	ix  *wiki.Index
}

func (w *wikiLive) set(dir string, ix *wiki.Index) {
	if w == nil {
		return
	}
	w.mu.Lock()
	w.dir, w.ix = dir, ix
	w.mu.Unlock()
}

func (w *wikiLive) get() (string, *wiki.Index) {
	if w == nil {
		return "", nil
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.dir, w.ix
}

func prepareWiki(pf *pluginFlags, ensureDir func(label, dir string), lines *[]string) {
	if f := wikiFlagsOf(pf); f.dir != "" {
		ensureDir("wiki dir", f.dir)
		seedWikiNote(f.dir, lines)
	}
}

func evalWiki(pf *pluginFlags, c *commonFlags, explicit map[string]bool) bool {
	f := wikiFlagsOf(pf)
	if explicit["wiki-dir"] || f.dir != "" {
		return false
	}
	lc, err := loadLaunchConfig(c.cfgDir)
	if err != nil || lc == nil {
		return false
	}
	sk, ok := lc.Skills["wiki"]
	if !ok || !sk.Enabled {
		return false
	}
	dir := sk.Settings["dir"]
	if fi, err := os.Stat(dir); dir == "" || err != nil || !fi.IsDir() {
		return false
	}
	f.dir = dir
	return true
}

func checkWikiDir(_ context.Context, e *doctorEnv) checkResult {
	if e.lc == nil || e.lc.Skills == nil {
		return checkResult{Status: statusSkip, Detail: "no wiki configured"}
	}
	wcfg := e.lc.Skills["wiki"]
	if wcfg == nil || wcfg.Settings == nil {
		return checkResult{Status: statusSkip, Detail: "no wiki configured"}
	}
	dir := expandPath(strings.TrimSpace(wcfg.Settings["dir"]))
	if dir == "" {
		return checkResult{Status: statusSkip, Detail: "no wiki dir configured"}
	}
	info, err := os.Stat(dir)
	if err != nil {
		return checkResult{Status: statusFail,
			Detail: fmt.Sprintf("wiki dir %s: %v", dir, err),
			Fix:    "create it or update the wiki.settings.dir in config.json"}
	}
	if !info.IsDir() {
		return checkResult{Status: statusFail,
			Detail: fmt.Sprintf("wiki path %s is not a directory", dir),
			Fix:    "point wiki.settings.dir at an actual directory"}
	}
	files, _ := os.ReadDir(dir)
	mdCount := 0
	for _, f := range files {
		if strings.HasSuffix(strings.ToLower(f.Name()), ".md") {
			mdCount++
		}
	}
	if mdCount == 0 {
		return checkResult{Status: statusWarn,
			Detail: fmt.Sprintf("wiki dir %s exists but contains no markdown files — wiki_search/wiki_list will return empty", dir),
			Fix:    "drop .md notes into the dir, OR point wiki.settings.dir at an existing notes directory"}
	}
	return checkResult{Status: statusOK,
		Detail: fmt.Sprintf("wiki dir %s OK (%d markdown file(s))", dir, mdCount)}
}

func checkWikiFreshness(_ context.Context, e *doctorEnv) checkResult {
	if e.lc == nil || e.lc.Skills == nil {
		return checkResult{Status: statusSkip, Detail: "no wiki configured"}
	}
	wcfg := e.lc.Skills["wiki"]
	if wcfg == nil || wcfg.Settings == nil {
		return checkResult{Status: statusSkip, Detail: "no wiki configured"}
	}
	dir := expandPath(strings.TrimSpace(wcfg.Settings["dir"]))
	if dir == "" {
		return checkResult{Status: statusSkip, Detail: "no wiki dir configured"}
	}
	absVault, _ := filepath.Abs(dir)
	h := fnv.New64a()
	_, _ = h.Write([]byte(absVault))
	sidecar := filepath.Join(e.c.dataDir, "wiki", fmt.Sprintf("%x.json", h.Sum64()))
	sideInfo, err := os.Stat(sidecar)
	if err != nil {
		return checkResult{Status: statusOK,
			Detail: "wiki sidecar not present (will be built on first search)"}
	}
	sideMtime := sideInfo.ModTime()

	var staleFiles []string
	err = filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if d.Name() != "." && strings.HasPrefix(d.Name(), ".") {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(strings.ToLower(d.Name()), ".md") {
			return nil
		}
		info, ierr := d.Info()
		if ierr != nil {
			return nil
		}
		if info.ModTime().After(sideMtime) {
			rel, _ := filepath.Rel(dir, path)
			staleFiles = append(staleFiles, filepath.ToSlash(rel))
		}
		return nil
	})
	if err != nil {
		return checkResult{Status: statusWarn,
			Detail: fmt.Sprintf("wiki freshness walk failed: %v", err)}
	}
	if len(staleFiles) == 0 {
		return checkResult{Status: statusOK,
			Detail: fmt.Sprintf("wiki index fresh (sidecar mtime %s)", sideMtime.Format("2006-01-02 15:04:05"))}
	}
	preview := staleFiles
	const maxShown = 5
	suffix := ""
	if len(preview) > maxShown {
		preview = preview[:maxShown]
		suffix = fmt.Sprintf(" (+%d more)", len(staleFiles)-maxShown)
	}
	return checkResult{Status: statusWarn,
		Detail: fmt.Sprintf("%d file(s) on disk newer than wiki index%s: %s — search will return stale results until next wiki_search re-indexes",
			len(staleFiles), suffix, strings.Join(preview, ", ")),
		Fix: "run `tenant wiki reindex` OR fire any wiki_search call to trigger lazy reindex"}
}

var wikiProbeTimeout = 10 * time.Second

func buildWikiIndex(ctx context.Context, c *commonFlags, router *model.Router, dir string, check func(string, fs.FileInfo) error) (*wiki.Index, error) {
	emb, embProfile, err := router.EmbedderForRole(ctx, model.RoleEmbedder)
	if err != nil {
		return nil, fmt.Errorf("wiki plugin: resolve embedder: %w", err)
	}
	return openWikiIndex(ctx, c.dataDir, dir, embProfile.Model, embProfile.EmbedDim, emb, check)
}

func openWikiIndex(ctx context.Context, dataDir, dir, embModel string, dim int, emb model.Embedder, check func(string, fs.FileInfo) error) (*wiki.Index, error) {
	pctx, cancel := context.WithTimeout(ctx, wikiProbeTimeout)
	probe, perr := emb.Embed(pctx, []string{"wiki embedder fingerprint probe"})
	cancel()
	if perr == nil && len(probe) == 1 && len(probe[0]) > 0 {
		dim = len(probe[0])
	} else {
		wiki.EmbedderProbeFailed.Log(ctx, "declared_dim", dim, "err", perr)
	}
	embedID := embModel + "/" + strconv.Itoa(dim)
	ix, err := wiki.New(dir, wikiSidecar(dataDir, dir), embedID, emb)
	if err != nil {
		return nil, fmt.Errorf("wiki plugin: %w", err)
	}
	ix.SetReadCheck(check)
	ix.ReindexBehind(ctx, func(rerr error) {
		if rerr != nil {
			wiki.ReindexFailed.Log(ctx, "err", rerr)
		}
	})
	return ix, nil
}

func wikiSidecar(dataDir, dir string) string {
	absVault, _ := filepath.Abs(dir)
	h := fnv.New64a()
	_, _ = h.Write([]byte(absVault))
	return filepath.Join(dataDir, "wiki", fmt.Sprintf("%x.json", h.Sum64()))
}

func fileToolReadCheck(r osys.Roots) func(path string, opened fs.FileInfo) error {
	return func(p string, opened fs.FileInfo) error {
		if opened != nil {
			return r.CheckOpenedRead(opened)
		}
		return r.Check(p, false)
	}
}

func fileToolSaveCheck(r osys.Roots) func(path string, opened fs.FileInfo) error {
	r.Write = nil
	return func(p string, opened fs.FileInfo) error {
		if opened != nil {
			return r.CheckOpenedWrite(opened)
		}
		return r.Check(p, true)
	}
}
