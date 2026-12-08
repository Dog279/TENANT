package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"tenant/internal/tui"
)

// A hand edit to settings.<agent>.json is applied to the live rules and the
// host broker's modes; the process's own state (already equal) is a no-op.
func TestApplySettingsFile_HandEditsApplyLive(t *testing.T) {
	cfg := t.TempDir()
	rules := newToolRules()
	broker := newApprovalBroker(nil)
	broker.SetRules(rules)
	var mu sync.Mutex
	stg := &settings{Tools: map[string]bool{}}

	// Nothing on disk yet → nothing to apply.
	if got := applySettingsFile(cfg, "main", broker, rules, &mu, stg); got != "" {
		t.Fatalf("empty file should change nothing, got %q", got)
	}

	body := `{"tools":{},"permissions":{"exec":"allow","bogus":"allow"},"tool_rules":{"delete_*":"deny","write_note":"allow","bad one":"allow"}}`
	if err := os.WriteFile(filepath.Join(cfg, "settings.main.json"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	got := applySettingsFile(cfg, "main", broker, rules, &mu, stg)
	if got != "2 tool rule(s) (1 invalid skipped), 1 category mode(s)" {
		t.Fatalf("summary = %q", got)
	}
	if m, _, _ := rules.Lookup("mcp:h:1:delete_x"); m != "deny" {
		t.Error("rule from the file should be live")
	}
	if broker.Modes()["exec"] != "allow" {
		t.Error("category mode from the file should be live")
	}
	if stg.ToolRules["write_note"] != "allow" || stg.Permissions["exec"] != "allow" {
		t.Errorf("the live settings object must track the file, got rules=%v perms=%v", stg.ToolRules, stg.Permissions)
	}
	// Same content again → no change reported (our own saves never re-trigger).
	if got := applySettingsFile(cfg, "main", broker, rules, &mu, stg); got != "" {
		t.Errorf("unchanged file should be a no-op, got %q", got)
	}
	// A corrupt file is reported, not applied.
	_ = os.WriteFile(filepath.Join(cfg, "settings.main.json"), []byte("{not json"), 0o644)
	if got := applySettingsFile(cfg, "main", broker, rules, &mu, stg); got == "" || rules.Mode("mcp:h:1:delete_x") != "deny" {
		t.Errorf("corrupt file: got %q, rules intact=%v", got, rules.Mode("mcp:h:1:delete_x") == "deny")
	}
}

// A hand edit reloads the known_categories marker with the modes, and the
// live settings keep the file's marker and the announced one (TEN-343).
func TestApplySettingsFile_ReloadKeepsKnownMarker(t *testing.T) {
	cfg := t.TempDir()
	write := func(exec, known string) {
		t.Helper()
		body := `{"permissions":{"exec":"` + exec + `","write":"ask","destructive":"ask","web":"ask","send":"ask","egress":"ask","mcp":"ask","sandbox":"ask"},` +
			`"known_categories":[` + known + `],"announced_categories":["egress","mcp","sandbox"]}`
		if err := os.WriteFile(filepath.Join(cfg, "settings.main.json"), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	six := `"exec","write","destructive","web","send","egress"`
	write("ask", six)
	stg, err := loadSettings(cfg, "main")
	if err != nil {
		t.Fatal(err)
	}
	broker := newApprovalBroker(nil)
	broker.LoadModes(stg.Permissions, stg.KnownCategories)
	var mu sync.Mutex

	// A mode edit keeps the marker: egress stays chosen.
	write("allow", six)
	if got := applySettingsFile(cfg, "main", broker, nil, &mu, stg); got != "1 category mode(s)" {
		t.Fatalf("summary = %q", got)
	}
	if got := strings.Join(broker.NewCategories(), ","); got != "mcp,sandbox,computer" {
		t.Fatalf("NewCategories = %q, want mcp,sandbox,computer", got)
	}
	if len(stg.KnownCategories) != 6 || len(stg.AnnouncedCategories) != 3 {
		t.Fatalf("live settings lost a marker: known %v announced %v", stg.KnownCategories, stg.AnnouncedCategories)
	}

	// A marker-only edit reloads too.
	write("allow", six+`,"mcp"`)
	if got := applySettingsFile(cfg, "main", broker, nil, &mu, stg); got != "the known categories" {
		t.Fatalf("summary = %q", got)
	}
	if got := strings.Join(broker.NewCategories(), ","); got != "sandbox,computer" {
		t.Fatalf("NewCategories = %q, want sandbox,computer", got)
	}
	if got := applySettingsFile(cfg, "main", broker, nil, &mu, stg); got != "" {
		t.Errorf("unchanged file should be a no-op, got %q", got)
	}
}

// notADir returns a path under which nothing can be written on any OS: a
// regular file standing where a config directory should be.
func notADir(t *testing.T) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(p, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// "Approve always" on a prompt a tool rule forced saves an allow rule. When the
// settings file cannot be written the operator is told — the rule is live, but a
// restart would lose it — instead of believing it was saved.
func TestApproveAlways_SaveFailureTellsOperator(t *testing.T) {
	cfgDir := notADir(t)
	var told []string
	stg := &settings{}
	rules := newToolRules()
	rules.Load(map[string]string{"write_note": "ask"})
	rules.SetPersist(func(r map[string]string) {
		stg.ToolRules = r
		saveSettingsOrTell(stg, cfgDir, "main", func(s string) { told = append(told, s) })
	})
	broker := newApprovalBroker(nil)
	broker.SetRules(rules)
	go func() {
		req := <-broker.Requests()
		broker.Resolve(req.ID, tui.ApproveAlways)
	}()
	if !broker.Confirm(context.Background(), "write_note", "a note") {
		t.Fatal("approve always must let the action run")
	}
	if len(told) != 1 || !strings.Contains(told[0], "not saved") {
		t.Fatalf("the operator was told %q, want one not-saved notice", told)
	}
	if m, _, _ := rules.Lookup("write_note"); m != "allow" {
		t.Errorf("the rule is still live until restart, got %q", m)
	}
}

// C-4: "Keep them at Ask" saves once for each new category while the settings
// watcher may tick at any moment. The persist hook changes stg and the file
// in one hold, and the watcher reads the file in one, so it never mistakes
// the process's own save for an edit and puts a kept category back to New.
func TestSettingsWatcher_KeepsTheMarkerAcrossSaves(t *testing.T) {
	for round := range 30 {
		cfg := t.TempDir()
		body := `{"permissions":{"exec":"ask","write":"ask","destructive":"ask","web":"ask","send":"ask","egress":"ask","mcp":"ask","sandbox":"ask"}}`
		if err := os.WriteFile(filepath.Join(cfg, "settings.main.json"), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		stg, err := loadSettings(cfg, "main")
		if err != nil {
			t.Fatal(err)
		}
		broker := newApprovalBroker(nil)
		broker.LoadModes(stg.Permissions, stg.KnownCategories)
		var mu sync.Mutex
		broker.SetPersist(persistModes(stg, &mu, cfg, "main", func(msg string) { t.Error(msg) }))
		stop, watched := make(chan struct{}), make(chan struct{})
		go func() { // a watcher ticking as fast as it can
			defer close(watched)
			for {
				select {
				case <-stop:
					return
				default:
					applySettingsFile(cfg, "main", broker, nil, &mu, stg)
				}
			}
		}()
		for _, c := range []string{"egress", "mcp", "sandbox", "computer"} { // POST /safety/new
			if _, err := broker.SetPermissionFrom("dashboard", c, "ask"); err != nil {
				t.Fatal(err)
			}
		}
		close(stop)
		<-watched
		applySettingsFile(cfg, "main", broker, nil, &mu, stg)
		if got := broker.NewCategories(); len(got) != 0 {
			fresh, _ := loadSettings(cfg, "main")
			t.Fatalf("round %d: after Keep them at Ask, New = %v; the file's known categories = %v", round, got, fresh.KnownCategories)
		}
	}
}

// TEN-428: the broker changes a mode just before its persist hook saves it.
// A watcher tick in that gap reads the older file; that's not an edit, and
// must not undo the change. A real edit after it still applies.
func TestApplySettingsFile_InFlightModeChangeSurvives(t *testing.T) {
	cfg := t.TempDir()
	path := filepath.Join(cfg, "settings.main.json")
	if err := os.WriteFile(path, []byte(`{"permissions":{"exec":"ask","write":"ask"}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	stg, err := loadSettings(cfg, "main")
	if err != nil {
		t.Fatal(err)
	}
	broker := newApprovalBroker(nil)
	broker.LoadModes(stg.Permissions, stg.KnownCategories)
	var mu sync.Mutex

	// Live change, not yet persisted: file and stg still say ask.
	broker.LoadModes(map[string]string{"exec": "allow", "write": "ask"}, stg.KnownCategories)
	if got := applySettingsFile(cfg, "main", broker, nil, &mu, stg); got != "" {
		t.Fatalf("the process's own unsaved change read as an edit: %q", got)
	}
	if broker.Modes()["exec"] != "allow" {
		t.Fatal("the in-flight mode change was reverted")
	}

	// A real hand edit still applies.
	if err := os.WriteFile(path, []byte(`{"permissions":{"exec":"ask","write":"allow"}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := applySettingsFile(cfg, "main", broker, nil, &mu, stg); got != "1 category mode(s)" {
		t.Fatalf("hand edit summary = %q", got)
	}
	if broker.Modes()["write"] != "allow" {
		t.Error("hand edit not applied")
	}
}
