package main

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"tenant/internal/fsperm"
	"tenant/internal/memory/soul"
	"tenant/internal/model/backend/claudecode"
)

func expandPath(p string) string {
	if p == "" {
		return p
	}
	if p == "~" {
		if h, err := os.UserHomeDir(); err == nil {
			return h
		}
		return p
	}
	if strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`) {
		if h, err := os.UserHomeDir(); err == nil {
			return filepath.Join(h, p[2:])
		}
	}
	return p
}

func defaultSQLDBPath() string {
	return expandPath(filepath.Join("~", "Desktop", "tenant.db"))
}

func ensureSetup(c *commonFlags, pf *pluginFlags) []string {
	var lines []string
	ensureDir := func(label, path string) {
		if path == "" {
			return
		}
		if fi, err := os.Stat(path); err == nil && fi.IsDir() {
			lines = append(lines, "found "+label+": "+path)
			return
		}
		if err := os.MkdirAll(path, 0o755); err != nil {
			lines = append(lines, "FAILED "+label+": "+err.Error())
			return
		}
		lines = append(lines, "created "+label+": "+path)
	}
	ensurePrivateDir := func(label, path string) {
		if path == "" {
			return
		}
		_, statErr := os.Stat(path)
		if err := fsperm.MkdirAll(path); err != nil {
			lines = append(lines, "FAILED "+label+": "+err.Error())
			return
		}
		if statErr == nil {
			lines = append(lines, "found "+label+": "+path)
		} else {
			lines = append(lines, "created "+label+": "+path)
		}
	}

	ensurePrivateDir("data dir", c.dataDir)
	ensurePrivateDir("config dir", c.cfgDir)

	soulPath := soul.Path(c.cfgDir, c.agent)
	if _, err := os.Stat(soulPath); err == nil {
		lines = append(lines, "found soul: "+soulPath)
	} else if serr := soul.NewDefault(c.agent).Save(c.cfgDir); serr != nil {
		lines = append(lines, "FAILED soul: "+serr.Error())
	} else {
		lines = append(lines, "created soul: "+soulPath)
	}

	for _, d := range plugins().All() {
		if d.Prepare != nil {
			d.Prepare(pf, ensureDir, &lines)
		}
	}
	return lines
}

func seedWikiNote(dir string, lines *[]string) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, e := range entries {
		n := strings.ToLower(e.Name())
		if strings.HasSuffix(n, ".md") || strings.HasSuffix(n, ".markdown") || strings.HasSuffix(n, ".txt") {
			return
		}
	}
	p := filepath.Join(dir, "welcome.md")
	content := "# Welcome to your Tenant wiki\n\n" +
		"Drop markdown notes in this folder. The agent can search them with " +
		"wiki_search and follow [[wikilinks]] between them.\n"
	if err := os.WriteFile(p, []byte(content), 0o644); err == nil {
		*lines = append(*lines, "seeded starter note: "+p)
	}
}

func healthCheck(ctx context.Context, c *commonFlags) []string {
	if c.backend == "echo" {
		return []string{"backend: echo (offline dev — responses are deterministic stubs)"}
	}
	var lines []string
	if c.backend == "claudecode" {
		if bin, err := claudecode.DiscoverBinary(c.vllmEndpoint); err == nil {
			lines = append(lines, "generation OK: claude CLI @ "+bin)
		} else {
			lines = append(lines, "GENERATION UNAVAILABLE: "+err.Error()+" — chat will fail")
		}
	} else if c.vllmEndpoint != "" {
		if reachable(ctx, c.vllmEndpoint+"/v1/models") {
			lines = append(lines, "generation OK: "+c.vllmModel+" @ "+c.vllmEndpoint)
		} else {
			lines = append(lines, "GENERATION UNREACHABLE: "+c.vllmEndpoint+" — chat will fail")
		}
	}
	switch {
	case c.embedEndpoint == "":
		lines = append(lines, "embeddings: in-process hash (no --embed-endpoint) — semantic recall degraded")
	case reachable(ctx, c.embedEndpoint+"/v1/models"):
		lines = append(lines, "embeddings: "+c.embedModel+" @ "+c.embedEndpoint+" is up; asking it for an embedding")
	default:
		lines = append(lines, "EMBEDDINGS UNREACHABLE: "+c.embedEndpoint+" — memory/wiki search degraded")
	}
	return lines
}

func reachable(ctx context.Context, url string) bool {
	cctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(cctx, http.MethodGet, url, nil)
	if err != nil {
		return false
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return false
	}
	_ = resp.Body.Close()
	return resp.StatusCode < 500
}
