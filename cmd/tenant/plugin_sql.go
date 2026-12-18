package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"tenant/internal/cmdreg"
	"tenant/internal/model"
	sqlp "tenant/internal/plugins/sql"
)

// sqlPlugin declares the SQL plugin: the agent queries a SQLite database.
// Configured by path (--sql-db, or `tenant setup`).
func sqlPlugin() *pluginDescriptor {
	return &pluginDescriptor{
		ID:     "sql",
		Events: sqlp.Events,
		External: func(settings map[string]string) map[string]string {
			return map[string]string{settings["db"]: "SQL plugin database"}
		},
		PointedSecrets: sqlDatabaseFiles,
		Flags:          bindSQLFlags,
		On:             func(pf *pluginFlags) bool { return sqlFlagsOf(pf).db != "" },
		ApplyConfig:    applySQLConfig,
		ExpandPaths:    expandSQLPaths,
		Launch:         launchSQL,
		Relaunch:       true, // config edits apply on /disable → /enable (TEN-483)
		Prepare:        prepareSQL,
		Eval:           evalSQL,
		Title:          "SQL (SQLite database)",
		Version:        1,
		Tools:          func() []model.ToolSpec { return sqlp.NewDispatcher(nil, sqlp.Policy{}).Tools() },
		Configure: func() skillKind {
			return skillKind{ID: "sql", Label: "SQL (SQLite database)", Wired: true, Fields: []skillKindField{
				{Key: "db", Prompt: "SQLite database file path", Validate: validateSQLiteFile},
			}}
		},
		SetupOnly:  true,
		SetupOrder: 2,
		Actions:    map[string]string{"sql_ddl": catDestructive},
		StubHint:   "relaunch with --sql-db <file>",
		CLI: []*cliCommand{
			{Names: []string{"sql"}, Section: "plugins", Run: cmdSQL,
				Summary: "the agent queries a SQLite database",
				Rows:    []cmdreg.Row{{Syntax: `sql "<q>" --db FILE`, Desc: "the agent queries a SQLite database (read; --allow-write)"}}},
		},
	}
}

// sqlFlags are the SQL plugin's launch flags.
type sqlFlags struct {
	db         string
	allowWrite bool
}

func sqlFlagsOf(pf *pluginFlags) *sqlFlags { return flagsOf[sqlFlags](pf, "sql") }

func bindSQLFlags(fs *flag.FlagSet) any {
	f := &sqlFlags{}
	fs.StringVar(&f.db, "sql-db", "", "enable the sql plugin over this SQLite file")
	fs.BoolVar(&f.allowWrite, "sql-allow-write", false, "permit SQL INSERT/UPDATE/DELETE")
	return f
}

func applySQLConfig(pf *pluginFlags, s savedConfig) {
	if f := sqlFlagsOf(pf); !s.set["sql-db"] {
		f.db = firstNonEmpty(f.db, s.get("db"))
	}
}

func expandSQLPaths(pf *pluginFlags) { f := sqlFlagsOf(pf); f.db = expandPath(f.db) }

// launchSQL opens the database named by --sql-db. Writes follow the
// --sql-allow-write flag alone (DDL always asks).
func launchSQL(_ context.Context, e *pluginEnv) ([]plugin, func(), error) {
	f := sqlFlagsOf(e.pf)
	if f.db == "" {
		return nil, nil, nil
	}
	db, err := sqlp.Open(sqlp.Config{Driver: "sqlite", DSN: f.db})
	if err != nil {
		return nil, nil, fmt.Errorf("sql plugin: %w", err)
	}
	return []plugin{sqlp.NewDispatcher(db, sqlp.Policy{AllowWrite: f.allowWrite, Confirm: e.confirm})}, func() { _ = db.Close() }, nil
}

// sqlDatabaseFiles lists the SQL plugin's database and its -wal, -shm and
// -journal, by flag and by saved setting, for the file tools to refuse: the
// plugin keeps the database open in this process, and a file-tool read would
// close a descriptor of it and drop SQLite's lock (TEN-701). The list is
// worked out when the file tools start, so it covers the database configured
// then; one set or changed while Tenant runs is covered from the next start
// (TEN-704). A path that is a folder is skipped: a guard on a folder would
// make everything in it secret.
func sqlDatabaseFiles(pf *pluginFlags, settings map[string]string) []string {
	var out []string
	for _, db := range []string{sqlFlagsOf(pf).db, expandPath(strings.TrimSpace(settings["db"]))} {
		if db == "" || db == ":memory:" {
			continue
		}
		if info, err := os.Stat(db); err == nil && info.IsDir() {
			continue
		}
		out = append(out, db, db+"-wal", db+"-shm", db+"-journal")
	}
	return out
}

func prepareSQL(pf *pluginFlags, ensureDir func(label, dir string), _ *[]string) {
	if f := sqlFlagsOf(pf); f.db != "" {
		ensureDir("sql dir", filepath.Dir(f.db))
	}
}

// evalSQL auto-detects the operator's real database, if they have one.
func evalSQL(pf *pluginFlags, c *commonFlags, explicit map[string]bool) bool {
	f := sqlFlagsOf(pf)
	if explicit["sql-db"] || f.db != "" || c.dataDir == "" {
		return false
	}
	candidate := findFirstExisting(
		filepath.Join(c.dataDir, "tenant.db"),
		filepath.Join(c.dataDir, "eval.db"),
	)
	if candidate == "" {
		return false
	}
	f.db = candidate
	f.allowWrite = true
	return true
}

// validateSQLiteFile rejects a folder for the SQL database path: SQLite needs
// a file, and a folder there failed every launch.
func validateSQLiteFile(v string) error {
	if st, err := os.Stat(expandPath(strings.TrimSpace(v))); err == nil && st.IsDir() {
		return fmt.Errorf("%s is a folder; give a database file path inside it, e.g. %s", v, filepath.Join(v, "tenant.db"))
	}
	return nil
}
