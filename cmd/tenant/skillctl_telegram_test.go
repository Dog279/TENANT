package main

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const testTelegramToken = "123456789:AAEhBOweik6ad-9_x"

func TestValidateTelegramToken(t *testing.T) {
	for _, ok := range []string{testTelegramToken, " " + testTelegramToken + "\n"} {
		if err := validateTelegramToken(ok); err != nil {
			t.Errorf("%q rejected: %v", ok, err)
		}
	}
	for _, bad := range []string{"", "AAEhBOweik6ad", "abc:def", ":AAEh", "123456789:", "123456789:AA Eh", "123456789:AA/Eh", "123:AA:Eh"} {
		err := validateTelegramToken(bad)
		if err == nil {
			t.Errorf("%q accepted", bad)
		} else if bad != "" && strings.Contains(err.Error(), bad) {
			t.Errorf("the error echoes the token: %v", err)
		}
	}
}

func TestValidateTelegramUserID(t *testing.T) {
	for _, ok := range []string{"", "  ", "123456789"} {
		if err := validateTelegramUserID(ok); err != nil {
			t.Errorf("%q rejected: %v", ok, err)
		}
	}
	for _, bad := range []string{"@me", "12a", "-5"} {
		if validateTelegramUserID(bad) == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

// The probe names the bot on success, and a refused token is an error that
// does not carry it.
func TestProbeTelegram(t *testing.T) {
	status, body := http.StatusOK, `{"ok":true,"result":{"id":1,"is_bot":true,"username":"tenant_bot"}}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/bot"+testTelegramToken+"/getMe" {
			http.NotFound(w, r)
			return
		}
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}))
	defer srv.Close()
	who, err := probeTelegramAt(context.Background(), testTelegramToken, srv.URL)
	if err != nil || who != "@tenant_bot" {
		t.Fatalf("probe = %q, %v", who, err)
	}
	status, body = http.StatusUnauthorized, `{"ok":false,"description":"Unauthorized: `+testTelegramToken+`"}`
	_, err = probeTelegramAt(context.Background(), testTelegramToken, srv.URL)
	if err == nil || strings.Contains(err.Error(), testTelegramToken) {
		t.Errorf("refused probe err = %v (must fail without the token)", err)
	}
	if _, err := probeTelegramAt(context.Background(), "", srv.URL); err == nil {
		t.Error("no token must fail")
	}
}

// /configure telegram hands the relay the token and the operator and saves
// the relay on; with no operator the relay is still turned on.
func TestConfigureTelegramTurnsTheRelayOn(t *testing.T) {
	for _, op := range []string{"42", ""} {
		dir := t.TempDir()
		kind := telegramSkillKind()
		kind.Probe = func(context.Context, *credentials, map[string]string, func() error) (string, error) {
			return "@bot", nil
		}
		sc := newSkillCfgControl(dir, map[string]skillKind{"telegram": kind}, nil)
		var token, operator string
		called := false
		sc.onTelegramConfigured = func(tok, o string) error { token, operator, called = tok, o, true; return nil }
		out, err := sc.SkillConfigure([]string{"telegram", "token=" + testTelegramToken, "operator_id=" + op}, true)
		if err != nil {
			t.Fatal(err)
		}
		if !called || token != testTelegramToken || operator != op {
			t.Errorf("operator %q: the relay got token %q, operator %q (called %v)", op, token, operator, called)
		}
		lc, err := loadLaunchConfig(dir)
		if err != nil {
			t.Fatal(err)
		}
		if !lc.Telegram.Enabled || lc.Telegram.OperatorID != op {
			t.Errorf("operator %q: telegram config = %+v", op, lc.Telegram)
		}
		if (op == "") != strings.Contains(out, "/telegram allow") {
			t.Errorf("operator %q: the output should say how to set one only when none is set:\n%s", op, out)
		}
	}
}

// checkTelegram: off → SKIP; on (as a skill or as the relay) without a
// token, or with a malformed one → FAIL.
func TestDoctor_CheckTelegram(t *testing.T) {
	t.Setenv("TELEGRAM_BOT_TOKEN", "")
	e := &doctorEnv{c: &commonFlags{cfgDir: t.TempDir()}, lc: &launchConfig{}}
	if r := checkTelegram(context.Background(), e); r.Status != statusSkip {
		t.Errorf("off → SKIP, got %v: %q", r.Status, r.Detail)
	}
	e.lc.Skills = map[string]*skillConfig{"telegram": {Enabled: true}}
	if r := checkTelegram(context.Background(), e); r.Status != statusFail || !strings.Contains(r.Fix, "TELEGRAM_BOT_TOKEN") {
		t.Errorf("skill on w/o token → FAIL naming the env var, got %v: %q", r.Status, r.Fix)
	}
	e.lc.Skills = nil
	e.lc.Telegram.Enabled = true
	t.Setenv("TELEGRAM_BOT_TOKEN", "not a token")
	if r := checkTelegram(context.Background(), e); r.Status != statusFail || strings.Contains(r.Detail, "not a token") {
		t.Errorf("relay on with a malformed token → FAIL without echoing it, got %v: %q", r.Status, r.Detail)
	}
}
