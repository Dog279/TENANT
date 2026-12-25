package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"runtime"
	"strings"
	"testing"

	"tenant/internal/dashboard"
	"tenant/internal/lifecycle"
	"tenant/internal/orchestra"
)

func setLimit(t *testing.T, d dashAgents, key, value string) orchestra.LimitRow {
	t.Helper()
	row, err := d.SetLimit(key, value)
	if err != nil {
		t.Fatalf("SetLimit(%s, %q): %v", key, value, err)
	}
	return row
}

func readConfigMap(t *testing.T, dir string) map[string]any {
	t.Helper()
	b, err := os.ReadFile(launchConfigPath(dir))
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func TestSetLimit_ChangesOneKey(t *testing.T) {
	d, _, dir := dashTeam(t)
	fixture := `{"provider":"gpu","plan_loop_ceiling":33,
		"providers":{"gpu":{"kind":"vllm","endpoint":"http://localhost:8000","model":"m"}},
		"agents":{"mine":{"provider":"gpu","soul":"Be terse."}},
		"dashboard":{"enabled":true,"lan":{"enabled":true,"addr":"127.0.0.1:0"}},
		"cron":{"allow_exec":true},
		"budgets":{"max_agents_per_run":9,"max_wall_time":"1h0m0s","input_cost_per_million_usd":0.075}}`
	if err := os.WriteFile(launchConfigPath(dir), []byte(fixture), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := persistLaunchConfig(dir, nil, func(*launchConfig) {}); err != nil {
		t.Fatal(err)
	}
	want := readConfigMap(t, dir)
	budgets := want["budgets"].(map[string]any)
	if budgets["max_agents_per_run"] != 9.0 || want["plan_loop_ceiling"] != 33.0 {
		t.Fatalf("the fixture did not load: %v", want)
	}
	for _, c := range []struct {
		key, value string
		saved      any
		shown      string
	}{
		{"max_tokens_per_run", "5000", 5000.0, "5000"},
		{"max_cost_usd", "2.50", 2.5, "$2.50"},
		{"max_wall_time", "30m", "30m0s", "30m"},
		{"max_wall_time", "0", nil, "off"},
		{"max_tokens_per_run", "", nil, "off"},
		{"max_concurrent_subagents", "6", 6.0, "6"},
		{"max_concurrent_subagents", "0", nil, "4"},
	} {
		row := setLimit(t, d, c.key, c.value)
		if c.saved == nil {
			delete(budgets, c.key)
		} else {
			budgets[c.key] = c.saved
		}
		if got := readConfigMap(t, dir); string(mustJSON(t, got)) != string(mustJSON(t, want)) {
			t.Errorf("%s=%q left config.json as\n%v\nwant\n%v", c.key, c.value, got, want)
		}
		tui, err := d.ac.Limits()
		if err != nil {
			t.Fatal(err)
		}
		shown := ""
		for _, r := range tui {
			if r.Key == c.key {
				shown = r.Value
			}
		}
		if row.Value != c.shown || shown != c.shown {
			t.Errorf("%s=%q shows %q on the page and %q in /agents limits, want %q", c.key, c.value, row.Value, shown, c.shown)
		}
	}
}

func TestSetLimit_NeverReplacesAFileItCannotRead(t *testing.T) {
	d, _, dir := dashTeam(t)
	path := launchConfigPath(dir)
	good, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var pe dashboard.PlainError
	if _, err := d.SetLimit("max_wall_time", "abc"); !errors.As(err, &pe) {
		t.Errorf("a bad value: %v, want a sentence for the page", err)
	}
	keeps := func(what, body string) {
		t.Helper()
		if _, err := d.SetLimit("max_tokens_per_run", "5000"); err == nil || errors.As(err, &pe) {
			t.Errorf("%s: err %v, want the failure itself", what, err)
		}
		_ = os.Chmod(path, 0o600)
		if got, _ := os.ReadFile(path); string(got) != body {
			t.Errorf("%s: config.json was replaced by\n%s", what, got)
		}
	}
	for what, body := range map[string]string{
		"cut short": string(good[:len(good)/2]), "empty": "", "a wrong type": `{"plan_loop_ceiling":"many"}`,
	} {
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		keeps(what, body)
	}
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		return
	}
	if err := os.WriteFile(path, good, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0); err != nil {
		t.Fatal(err)
	}
	keeps("unreadable", string(good))
}

func TestSetLimit_AppliesFromTheNextRun(t *testing.T) {
	d, _, dir := dashTeam(t)
	echo, _ := echoTeam(t, orchestra.Budgets{}, 0)
	cfg := echo.cfg
	cfg.CfgDir = dir
	life := lifecycle.New(testLog())
	t.Cleanup(func() { _ = life.Shutdown() })
	for name, rt := range map[string]*TeamRuntime{"team": newTeamRuntime(cfg), "research": ownResearchRuntime(life, cfg)} {
		t.Run(name, func(t *testing.T) {
			t.Cleanup(rt.Close)
			ctx := context.Background()
			spawn := func() error {
				id, err := rt.Spawn(ctx, "worker", "say hello")
				if err != nil {
					return err
				}
				rt.mu.Lock()
				done := rt.agents[id].done
				rt.mu.Unlock()
				<-done
				return nil
			}
			setLimit(t, d, "max_agents_per_run", "1")
			setLimit(t, d, "max_concurrent_subagents", "0")
			rt.BeginRun(ctx)
			if err := spawn(); err != nil {
				t.Fatal(err)
			}
			setLimit(t, d, "max_agents_per_run", "2")
			setLimit(t, d, "max_concurrent_subagents", "6")
			setLimit(t, d, "bus_history_cap", "3")
			if err := spawn(); err == nil || !strings.Contains(err.Error(), "agents per run") {
				t.Errorf("the running run's second sub-agent: %v, want the old limit of 1", err)
			}
			if got := rt.maxConcurrent(); got != 4 {
				t.Errorf("sub-agents at once in the running run = %d, want the old 4", got)
			}
			rt.EndRun()

			for i := range 2 {
				if err := spawn(); err != nil {
					t.Fatalf("sub-agent %d of the next run: %v, want the new limit of 2", i+1, err)
				}
			}
			if err := spawn(); err == nil {
				t.Error("the next run took a third sub-agent past its limit of 2")
			}
			if got := rt.maxConcurrent(); got != 6 {
				t.Errorf("sub-agents at once = %d, want 6", got)
			}
			for range 5 {
				_ = rt.cfg.Bus.Send(orchestra.Message{From: "main", Content: "x"})
			}
			if got := len(rt.cfg.Bus.History("main")); got != 3 {
				t.Errorf("%d messages kept, want 3", got)
			}
		})
	}
}
