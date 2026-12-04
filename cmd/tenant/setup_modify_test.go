package main

import (
	"bufio"
	"path/filepath"
	"strings"
	"testing"
)

// TEN-477: Modify → Skills → sql edits only that skill and saves; the
// provider, embeddings and gateway steps never run.
func TestModifySections_EditsOneSkill(t *testing.T) {
	picks := []string{"skills", "sql", "save"}
	old := selectOne
	selectOne = func(title string, opts []pickOption, cur string) string {
		v := picks[0]
		picks = picks[1:]
		return v
	}
	defer func() { selectOne = old }()

	db := filepath.Join(t.TempDir(), "tenant.db")
	in := bufio.NewReader(strings.NewReader("y\n" + db + "\n"))
	lc := &launchConfig{Provider: "vllm", Skills: map[string]*skillConfig{}}
	creds := &credentials{Secrets: map[string]string{}}
	fail := func() { t.Fatal("a section that wasn't picked ran") }
	err := modifySections(in, lc, creds, t.TempDir(),
		func() error { fail(); return nil }, fail, fail, fail)
	if err != nil {
		t.Fatal(err)
	}
	if sc := lc.Skills["sql"]; sc == nil || !sc.Enabled || sc.Settings["db"] != db {
		t.Fatalf("sql skill = %+v", lc.Skills["sql"])
	}
	if len(lc.Skills) != 1 || lc.Provider != "vllm" {
		t.Errorf("other config changed: skills %v provider %q", lc.Skills, lc.Provider)
	}
}

// TEN-608: setup asks who can open the dashboard. Modify → Dashboard runs
// that step and no other; the step turns the network listener on or off in
// the config, shows the current choice first, and asks nothing when nobody
// is there to answer.
func TestSetup_DashboardReach(t *testing.T) {
	old := selectOne
	defer func() { selectOne = old }()

	picks := []string{"dashboard", "save"}
	selectOne = func(string, []pickOption, string) string { v := picks[0]; picks = picks[1:]; return v }
	ran := 0
	fail := func() { t.Fatal("a section that wasn't picked ran") }
	if err := modifySections(nil, &launchConfig{}, nil, t.TempDir(), func() error { fail(); return nil }, fail, fail, func() { ran++ }); err != nil || ran != 1 {
		t.Fatalf("Modify → Dashboard: ran the step %d times, err %v", ran, err)
	}

	lc := &launchConfig{}
	var title, shown string
	selectOne = func(ti string, opts []pickOption, cur string) string { title, shown = ti, cur; return "lan" }
	configureDashboardReach(true, lc)
	if !lc.Dashboard.LAN.Enabled || title != "Open the dashboard from" || shown != "local" {
		t.Fatalf("picking the network: enabled=%v, asked %q with %q shown", lc.Dashboard.LAN.Enabled, title, shown)
	}
	selectOne = func(_ string, _ []pickOption, cur string) string { shown = cur; return "local" }
	configureDashboardReach(true, lc)
	if lc.Dashboard.LAN.Enabled || shown != "lan" {
		t.Fatalf("picking this computer: enabled=%v, with %q shown", lc.Dashboard.LAN.Enabled, shown)
	}
	lc.Dashboard.LAN.Enabled = true
	selectOne = func(string, []pickOption, string) string { t.Fatal("asked with nobody to answer"); return "" }
	configureDashboardReach(false, lc)
	if !lc.Dashboard.LAN.Enabled {
		t.Fatal("a run with nobody to answer changed the choice")
	}
}
