package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"
	"unicode"
)

func resolveXBearer(cfgDir, flagBearer string) string {
	if b := strings.TrimSpace(flagBearer); b != "" {
		return b
	}
	if b := strings.TrimSpace(os.Getenv("X_BEARER_TOKEN")); b != "" {
		return b
	}
	if creds, err := loadCredentials(cfgDir); err == nil {
		return strings.TrimSpace(creds.Get(skillSecretID("x", "bearer")))
	}
	return ""
}

func xSkillKind() skillKind {
	return skillKind{
		ID:    "x",
		Label: "X / Twitter",
		Wired: true,
		SetupHint: "Paste your X app's token from developer.x.com (your app, then Keys and tokens). " +
			"No app? Signing in with your X account instead is done in the terminal on the computer running Tenant (tenant x --login).",
		Fields: []skillKindField{
			{
				Key:      "bearer",
				Prompt:   "X app token",
				Secret:   true,
				Required: true,
				Validate: validateXBearer,
			},
		},
		Probe: probeX,
	}
}

func validateXBearer(s string) error {
	s = strings.TrimSpace(s)
	if len(s) < 80 {
		return fmt.Errorf("too short (%d chars; X bearer tokens are 80+) — check you copied the full token", len(s))
	}
	for _, r := range s {
		if !(unicode.IsLetter(r) || unicode.IsDigit(r) || r == '-' || r == '_' || r == '%' || r == '.') {
			return fmt.Errorf("contains invalid character %q — bearer tokens are URL-safe base64", r)
		}
	}
	return nil
}

type xProbeDeps struct {
	HTTP interface {
		Do(*http.Request) (*http.Response, error)
	}
	baseURL string
}

func probeX(ctx context.Context, creds *credentials, _ map[string]string, _ func() error) (string, error) {
	return probeXWith(ctx, creds, xProbeDeps{})
}

func probeXWith(ctx context.Context, creds *credentials, deps xProbeDeps) (string, error) {
	bearer := strings.TrimSpace(creds.Get(skillSecretID("x", "bearer")))
	if bearer == "" {
		return "", fmt.Errorf("X bearer token is missing — run `/skill configure x <bearer>`")
	}
	doer := deps.HTTP
	if doer == nil {
		doer = http.DefaultClient
	}
	base := "https://api.x.com"
	if deps.baseURL != "" {
		base = deps.baseURL
	}
	req, err := http.NewRequestWithContext(ctx, "GET", base+"/2/users/me", nil)
	if err != nil {
		return "", fmt.Errorf("build request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+bearer)

	resp, err := doer.Do(req)
	if err != nil {
		return "", fmt.Errorf("could not reach x.com: %w", err)
	}
	defer resp.Body.Close()

	switch {
	case resp.StatusCode == 401:
		return "", fmt.Errorf("X returned 401 — bearer token is revoked or invalid")
	case resp.StatusCode == 403:
		return "", fmt.Errorf("X returned 403 — the app is missing read permissions (check developer.x.com)")
	case resp.StatusCode == 429:
		return "", fmt.Errorf("rate limited by X — try again in a few minutes")
	case resp.StatusCode >= 500:
		return "", fmt.Errorf("x.com server error (HTTP %d) — retry shortly", resp.StatusCode)
	case resp.StatusCode >= 400:
		return "", fmt.Errorf("X returned HTTP %d", resp.StatusCode)
	}

	var out struct {
		Data struct {
			Username string `json:"username"`
			Name     string `json:"name"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return "", fmt.Errorf("could not parse X response: %w", err)
	}
	if out.Data.Username == "" {
		return "X token valid", nil
	}
	return "@" + out.Data.Username, nil
}
