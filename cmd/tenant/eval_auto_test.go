package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"testing"
)

func TestAutoEnableEvalPlugins_AllOffBaseline(t *testing.T) {
	pf := &pluginFlags{}
	c := &commonFlags{dataDir: t.TempDir(), cfgDir: t.TempDir()}
	explicit := map[string]bool{}

	enabled := autoEnableEvalPlugins(pf, c, explicit)

	if !webFlagsOf(pf).on {
		t.Error("pf.web should be auto-enabled")
	}
	if !osFlagsOf(pf).on {
		t.Error("pf.osEnable should be auto-enabled")
	}
	if !osFlagsOf(pf).allowExec {
		t.Error("pf.osAllowExec should be set when os is auto-enabled")
	}
	if !osFlagsOf(pf).allowWrite {
		t.Error("pf.osAllowWrite should be set when os is auto-enabled")
	}

	has := map[string]bool{}
	for _, name := range enabled {
		has[name] = true
	}
	if !has["web"] {
		t.Error(`enabled should contain "web"`)
	}
	if !has["os"] {
		t.Error(`enabled should contain "os"`)
	}
}

func TestAutoEnableEvalPlugins_ExplicitOverrideRespected(t *testing.T) {
	pf := &pluginFlags{}
	c := &commonFlags{dataDir: t.TempDir(), cfgDir: t.TempDir()}
	explicit := map[string]bool{"web": true}

	enabled := autoEnableEvalPlugins(pf, c, explicit)

	if webFlagsOf(pf).on {
		t.Error("pf.web should NOT be flipped when explicitFlags[\"web\"] is true")
	}
	for _, name := range enabled {
		if name == "web" {
			t.Error(`"web" must not appear in enabled when explicitly overridden`)
		}
	}
}

func TestAutoEnableEvalPlugins_SQLAutoDetect(t *testing.T) {
	dataDir := t.TempDir()
	dbPath := filepath.Join(dataDir, "tenant.db")
	if err := os.WriteFile(dbPath, []byte("SQLite format 3\x00"), 0o644); err != nil {
		t.Fatal(err)
	}

	pf := &pluginFlags{}
	c := &commonFlags{dataDir: dataDir, cfgDir: t.TempDir()}
	explicit := map[string]bool{}

	enabled := autoEnableEvalPlugins(pf, c, explicit)

	hasSQL := false
	for _, name := range enabled {
		if name == "sql" {
			hasSQL = true
		}
	}
	if !hasSQL {
		t.Error("sql should be auto-detected when tenant.db exists in dataDir")
	}
	if sqlFlagsOf(pf).db != dbPath {
		t.Errorf("pf.sqlDB = %q, want %q", sqlFlagsOf(pf).db, dbPath)
	}
	if !sqlFlagsOf(pf).allowWrite {
		t.Error("pf.sqlAllowWrite should be set when sql is auto-detected")
	}
}

func TestAutoEnableEvalPlugins_WikiFromLaunchConfig(t *testing.T) {
	cfgDir := t.TempDir()
	wikiDir := t.TempDir()

	cfg := &launchConfig{
		Skills: map[string]*skillConfig{
			"wiki": {
				Enabled: true,
				Settings: map[string]string{
					"dir": wikiDir,
				},
			},
		},
	}
	cfgBytes, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cfgDir, "config.json"), cfgBytes, 0o644); err != nil {
		t.Fatal(err)
	}

	pf := &pluginFlags{}
	c := &commonFlags{dataDir: t.TempDir(), cfgDir: cfgDir}
	explicit := map[string]bool{}

	enabled := autoEnableEvalPlugins(pf, c, explicit)

	hasWiki := false
	for _, name := range enabled {
		if name == "wiki" {
			hasWiki = true
		}
	}
	if !hasWiki {
		enabledSorted := make([]string, len(enabled))
		copy(enabledSorted, enabled)
		sort.Strings(enabledSorted)
		t.Errorf("wiki should be auto-enabled from launchConfig; enabled = %v", enabledSorted)
	}
	if wikiFlagsOf(pf).dir != wikiDir {
		t.Errorf("pf.wikiDir = %q, want %q", wikiFlagsOf(pf).dir, wikiDir)
	}
}

func TestAutoEnableEvalPlugins_ExplicitWikiDirNotOverridden(t *testing.T) {
	cfgDir := t.TempDir()
	wikiDir := t.TempDir()

	cfg := &launchConfig{
		Skills: map[string]*skillConfig{
			"wiki": {
				Enabled: true,
				Settings: map[string]string{
					"dir": wikiDir,
				},
			},
		},
	}
	cfgBytes, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cfgDir, "config.json"), cfgBytes, 0o644); err != nil {
		t.Fatal(err)
	}

	pf := &pluginFlags{}
	c := &commonFlags{dataDir: t.TempDir(), cfgDir: cfgDir}
	explicit := map[string]bool{"wiki-dir": true}

	enabled := autoEnableEvalPlugins(pf, c, explicit)

	for _, name := range enabled {
		if name == "wiki" {
			t.Error("wiki should NOT be auto-enabled when explicitFlags[\"wiki-dir\"] is true")
		}
	}
}

func TestAutoEnableEvalPlugins_ExplicitSQLDBNotOverridden(t *testing.T) {
	dataDir := t.TempDir()
	dbPath := filepath.Join(dataDir, "tenant.db")
	if err := os.WriteFile(dbPath, []byte("SQLite format 3\x00"), 0o644); err != nil {
		t.Fatal(err)
	}

	pf := &pluginFlags{}
	c := &commonFlags{dataDir: dataDir, cfgDir: t.TempDir()}
	explicit := map[string]bool{"sql-db": true}

	enabled := autoEnableEvalPlugins(pf, c, explicit)

	for _, name := range enabled {
		if name == "sql" {
			t.Error("sql should NOT be auto-enabled when explicitFlags[\"sql-db\"] is true")
		}
	}
}

func TestAutoEnableEvalPlugins_NoDBFile_NoSQL(t *testing.T) {
	pf := &pluginFlags{}
	c := &commonFlags{dataDir: t.TempDir(), cfgDir: t.TempDir()}
	explicit := map[string]bool{}

	enabled := autoEnableEvalPlugins(pf, c, explicit)

	for _, name := range enabled {
		if name == "sql" {
			t.Error("sql should NOT be auto-enabled when no DB file exists")
		}
	}
}
