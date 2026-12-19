package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"tenant/internal/plugins/simplefin"
)

func simplefinSkillKind() skillKind {
	return skillKind{
		ID:    "simplefin",
		Label: "SimpleFIN — read-only bank/card balances + transactions",
		Wired: true,
		SetupHint: "Sign up at bridge.simplefin.org, link your banks THERE (credentials never touch tenant), " +
			"then create a setup token and paste it here. The token is claimed once and swapped for the " +
			"long-lived access URL automatically. Read-only by protocol — tenant cannot move money.",
		Fields: []skillKindField{{
			Key:      "access_url",
			Prompt:   "SimpleFIN setup token (from bridge.simplefin.org) — or an already-claimed access URL",
			Secret:   true,
			Required: true,
			Validate: validateNonEmpty("setup token / access URL"),
		}},
		Probe:        probeSimpleFIN,
		ProbeTimeout: 90 * time.Second,
	}
}

func probeSimpleFIN(ctx context.Context, creds *credentials, _ map[string]string, save func() error) (string, error) {
	return probeSimpleFINWith(ctx, creds, save, nil)
}

func probeSimpleFINWith(ctx context.Context, creds *credentials, save func() error, hc *http.Client) (string, error) {
	raw := strings.TrimSpace(creds.Get(skillSecretID("simplefin", "access_url")))
	if raw == "" {
		return "", errors.New("no setup token stored — run `/configure simplefin <setup-token>`")
	}
	if simplefin.LooksLikeSetupToken(raw) {
		var access string
		var err error
		if hc != nil {
			access, err = simplefin.Claim(ctx, raw, hc)
		} else {
			access, err = simplefin.Claim(ctx, raw, nil)
		}
		if err != nil {
			return "", err
		}
		creds.Set(skillSecretID("simplefin", "access_url"), access)
		if save != nil {
			if err := save(); err != nil {
				return "", fmt.Errorf("claimed OK but could not persist the access URL (the setup token is now consumed — mint a fresh one if this state is lost): %w", err)
			}
		}
		raw = access
	}
	cfg := simplefin.Config{AccessURL: raw}
	if hc != nil {
		cfg.HTTP = hc
	}
	svc, err := simplefin.Open(cfg)
	if err != nil {
		return "", err
	}
	now := time.Now()
	set, err := svc.Accounts(ctx, now.Add(-7*24*time.Hour), now)
	if err != nil {
		return "", err
	}
	orgs := map[string]bool{}
	for _, a := range set.Accounts {
		orgs[a.Org.Name] = true
	}
	identity := fmt.Sprintf("%d account(s) across %d institution(s)", len(set.Accounts), len(orgs))
	if len(set.Errors) > 0 {
		identity += " — bridge notices: " + strings.Join(set.Errors, "; ")
	}
	return identity, nil
}

func resolveSimpleFINAccessURL(ctx context.Context, cfgDir string) (string, error) {
	creds, err := loadCredentials(cfgDir)
	if err != nil {
		return "", fmt.Errorf("simplefin plugin: load credentials: %w", err)
	}
	raw := strings.TrimSpace(creds.Get(skillSecretID("simplefin", "access_url")))
	if raw == "" {
		return "", fmt.Errorf("simplefin plugin: %w yet — run `/configure simplefin <setup-token>`", errNotConfigured)
	}
	if simplefin.LooksLikeSetupToken(raw) {
		access, err := simplefin.Claim(ctx, raw, nil)
		if err != nil {
			return "", fmt.Errorf("simplefin plugin: claim setup token: %w", err)
		}
		creds.Set(skillSecretID("simplefin", "access_url"), access)
		if err := creds.Save(cfgDir); err != nil {
			return "", fmt.Errorf("simplefin plugin: claimed OK but could not persist the access URL (the one-time token is consumed — mint a fresh one if this state is lost): %w", err)
		}
		raw = access
	}
	return raw, nil
}
