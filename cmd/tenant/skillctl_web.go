package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
)

func webSkillKind() skillKind {
	return skillKind{
		ID:    "web",
		Label: "Web browsing (Chrome + optional search/reader services)",
		Wired: true,
		SetupHint: "Local Chrome extraction remains available. Jina Reader is OFF unless explicitly enabled; " +
			"when enabled, failed-page target URLs are sent to the third-party service r.jina.ai. " +
			"A Brave key is optional; without it, web_search uses DuckDuckGo.",
		Fields: []skillKindField{
			{
				Key:          "jina_reader",
				Prompt:       "Jina Reader fallback (sends failed-page target URLs to r.jina.ai, a third party)",
				Default:      "off",
				Options:      []string{"off", "on"},
				OptionLabels: []string{"Off — local Chrome extraction only", "On — send eligible failed-page URLs to Jina Reader"},
				Validate:     validateJinaReader,
			},
			{
				Key:      "brave_key",
				Prompt:   "Brave Search API key (optional)",
				Secret:   true,
				Required: false,
				Validate: validateBraveKey,
			},
		},
		Probe: probeWebBrave,
	}
}

func validateJinaReader(s string) error {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "off", "on":
		return nil
	default:
		return errors.New("must be off or on")
	}
}

func validateBraveKey(s string) error {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil
	}
	if len(s) < 20 {
		return fmt.Errorf("too short (%d chars; Brave keys are 30+) — verify on api.search.brave.com", len(s))
	}
	if strings.ContainsAny(s, " \t\n\r") {
		return errors.New("contains whitespace — strip surrounding spaces / newlines")
	}
	return nil
}

type webProbeDeps struct {
	HTTP interface {
		Do(*http.Request) (*http.Response, error)
	}
	baseURL string
}

func probeWebBrave(ctx context.Context, creds *credentials, _ map[string]string, _ func() error) (string, error) {
	return probeWebBraveWith(ctx, creds, webProbeDeps{})
}

func probeWebBraveWith(ctx context.Context, creds *credentials, deps webProbeDeps) (string, error) {
	key := creds.Get(skillSecretID("web", "brave_key"))
	if strings.TrimSpace(key) == "" {
		return "no Brave key configured — web_search uses DuckDuckGo (works without setup)", nil
	}

	doer := deps.HTTP
	if doer == nil {
		doer = http.DefaultClient
	}
	base := "https://api.search.brave.com"
	if deps.baseURL != "" {
		base = deps.baseURL
	}
	req, err := http.NewRequestWithContext(ctx, "GET", base+"/res/v1/web/search?q=test&count=1", nil)
	if err != nil {
		return "", fmt.Errorf("build request: %w", err)
	}
	req.Header.Set("X-Subscription-Token", key)
	req.Header.Set("Accept", "application/json")

	resp, err := doer.Do(req)
	if err != nil {
		return "", fmt.Errorf("could not reach Brave Search: %w", err)
	}
	defer resp.Body.Close()

	switch {
	case resp.StatusCode == 200:
		return "Brave key valid — web_search upgraded to Brave", nil
	case resp.StatusCode == 401 || resp.StatusCode == 403:
		return "", fmt.Errorf("Brave key rejected (HTTP %d) — verify it on api.search.brave.com", resp.StatusCode)
	case resp.StatusCode == 429:
		return "", fmt.Errorf("Brave quota exceeded (HTTP 429) — wait, or upgrade your plan")
	default:
		return "", fmt.Errorf("Brave Search returned HTTP %d", resp.StatusCode)
	}
}
