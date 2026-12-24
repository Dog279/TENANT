package config

import (
	"os"
	"reflect"
	"strings"
	"testing"
)

const oldCronConfig = `{
  "schema_version": 1,
  "cron": {
    "jobs": [
      {
        "id": "a1",
        "name": "brief",
        "spec": "0 9 * * *",
        "prompt": "write the brief",
        "enabled": true
      },
      {
        "id": "b2",
        "spec": "@daily",
        "prompt": "check the disks",
        "enabled": true,
        "kind": "prompt",
        "exec": true,
        "tz": "UTC",
        "fleet": [
          "m0123456789abcdef"
        ]
      }
    ],
    "timezone": "UTC",
    "allow_exec": true
  }
}`

func cronSection(t *testing.T, file string) string {
	t.Helper()
	_, rest, ok := strings.Cut(file, "\n  \"cron\": {")
	section, _, closed := strings.Cut(rest, "\n  }")
	if !ok || !closed {
		t.Fatalf("no cron section in %s", file)
	}
	return section
}

func savedConfig(t *testing.T, dir string) string {
	t.Helper()
	b, err := os.ReadFile(Path(dir))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestOldCronConfigSavesAsItWas(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(Path(dir), []byte(oldCronConfig), 0o600); err != nil {
		t.Fatal(err)
	}
	lc, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := lc.Save(dir); err != nil {
		t.Fatal(err)
	}
	got := savedConfig(t, dir)
	if was, now := cronSection(t, oldCronConfig), cronSection(t, got); was != now {
		t.Errorf("the cron section changed\nwas:%s\nnow:%s", was, now)
	}
	for _, key := range []string{"defaults", "agent_may", "use_default", "permissions"} {
		if strings.Contains(got, `"`+key+`"`) {
			t.Errorf("an untouched config gained %q", key)
		}
	}
}

func TestCronSettingsRoundTrip(t *testing.T) {
	dir := t.TempDir()
	want := Cron{
		Jobs: []CronJob{{
			ID: "a1", Spec: "@daily", Prompt: "check the disks", Enabled: true,
			UseDefault: []string{"exec", "fleet"}, Permissions: map[string]string{"send": "allow", "write": "deny"},
		}},
		Defaults: CronDefaults{
			Exec: true, Fleet: []string{"group:lab", "m0123456789abcdef"}, Permissions: map[string]string{"send": "deny"},
		},
		AgentMay: map[string]string{"host": "allow", "fleet-exec": "ask"},
	}
	if err := (&Launch{Cron: want}).Save(dir); err != nil {
		t.Fatal(err)
	}
	got, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got.Cron, want) {
		t.Fatalf("cron settings changed on the way through the file\ngot  %+v\nwant %+v", got.Cron, want)
	}

	if err := Persist(dir, got, func(lc *Launch) { lc.Cron.Defaults, lc.Cron.AgentMay = CronDefaults{}, nil }); err != nil {
		t.Fatal(err)
	}
	file := savedConfig(t, dir)
	for _, key := range []string{"defaults", "agent_may"} {
		if strings.Contains(file, `"`+key+`"`) {
			t.Errorf("emptied %q is still written:\n%s", key, file)
		}
	}
}
