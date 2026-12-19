package main

import (
	"bufio"
	"strings"
	"testing"
)

func feed(lines ...string) *bufio.Reader {
	return bufio.NewReader(strings.NewReader(strings.Join(lines, "\n") + "\n"))
}

func TestConfigureSkills_EndToEnd(t *testing.T) {
	dir := t.TempDir()
	creds, _ := loadCredentials(dir)

	validBearer := strings.Repeat("A", 90)
	in := feed(
		"y", "/tmp/wiki",
		"n",
		"n",
		"y", "bad", validBearer, "n",
		"y", "http://localhost:1234", "imsg-pass",
		"n",
		"n",
		"n",
		"n",
		"y",
	)

	out := configureSkills(in, nil, creds, dir)

	if out["wiki"] == nil || !out["wiki"].Enabled {
		t.Fatalf("wiki should be enabled, got %+v", out["wiki"])
	}
	if got := out["wiki"].Settings["dir"]; got != "/tmp/wiki" {
		t.Errorf("wiki dir = %q, want /tmp/wiki", got)
	}
	if out["sql"] != nil && out["sql"].Enabled {
		t.Error("sql should be skipped")
	}
	if out["gsuite"] != nil && out["gsuite"].Enabled {
		t.Error("gsuite should be skipped")
	}
	if out["x"] == nil || !out["x"].Enabled {
		t.Fatalf("x should be enabled, got %+v", out["x"])
	}
	if got := creds.Get(skillSecretID("x", "bearer")); got != validBearer {
		t.Errorf("x bearer = %q, want the valid 90-char token (re-ask should have replaced 'bad')", got)
	}
	if out["imessage"] == nil || !out["imessage"].Enabled {
		t.Fatalf("imessage should be enabled, got %+v", out["imessage"])
	}
	if got := out["imessage"].Settings["url"]; got != "http://localhost:1234" {
		t.Errorf("imessage url = %q", got)
	}
	if got := creds.Get(skillSecretID("imessage", "password")); got != "imsg-pass" {
		t.Errorf("imessage password should be in creds, got %q", got)
	}
	if _, leaked := out["imessage"].Settings["password"]; leaked {
		t.Error("secret password must NOT be written to non-secret Settings")
	}
	if out["discord"] != nil && out["discord"].Enabled {
		t.Error("discord should be skipped")
	}
	if out["os"] == nil || !out["os"].Enabled {
		t.Error("os should be enabled")
	}
}

func TestConfigureSkills_KeepSavedSecret(t *testing.T) {
	dir := t.TempDir()
	creds, _ := loadCredentials(dir)
	creds.Set(skillSecretID("imessage", "password"), "previously-saved")

	in := feed(
		"n",
		"n",
		"n",
		"n",
		"y", "http://new-url:9999", "",
		"n",
		"n",
		"n",
	)

	out := configureSkills(in, nil, creds, dir)

	if out["imessage"] == nil || !out["imessage"].Enabled {
		t.Fatalf("imessage should be enabled, got %+v", out["imessage"])
	}
	if got := out["imessage"].Settings["url"]; got != "http://new-url:9999" {
		t.Errorf("imessage url = %q, want the new url", got)
	}
	if got := creds.Get(skillSecretID("imessage", "password")); got != "previously-saved" {
		t.Errorf("blank password entry should KEEP the saved secret, got %q", got)
	}
}

func TestConfigureSkills_AbortDoesNotLeakSecret(t *testing.T) {
	const id = "leaktest"
	leak := skillKind{
		ID: id, Label: "Leak Test", Wired: true,
		Fields: []skillKindField{
			{Key: "token", Prompt: "secret token", Secret: true},
			{Key: "trigger", Prompt: "trigger", NoteAfter: func(string) (string, bool) {
				return "aborting on purpose", true
			}},
		},
	}
	dir := t.TempDir()
	creds, _ := loadCredentials(dir)
	lines := append(skipAll(), "y", "super-secret-token", "")
	out := configureSkillCatalog(feed(lines...), nil, creds, append(wizardCatalog(dir), leak))

	if out[id] != nil && out[id].Enabled {
		t.Error("aborted skill must not be enabled")
	}
	if got := creds.Get(skillSecretID(id, "token")); got != "" {
		t.Errorf("secret entered before an aborting NoteAfter leaked into creds: %q", got)
	}
}

func TestConfigureSkills_DisableTogglesOff(t *testing.T) {
	dir := t.TempDir()
	creds, _ := loadCredentials(dir)
	cur := map[string]*skillConfig{
		"os": {Enabled: true, Settings: map[string]string{}},
	}
	in := feed(skipAll()...)
	out := configureSkills(in, cur, creds, dir)
	if out["os"].Enabled {
		t.Error("answering n to an already-enabled skill should disable it")
	}
}

func skipAll() []string {
	out := make([]string, 0, len(setupPlugins()))
	for range setupPlugins() {
		out = append(out, "n")
	}
	return out
}
