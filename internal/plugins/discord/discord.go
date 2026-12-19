package discord

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const defaultBaseURL = "https://discord.com/api/v10"

const userAgent = "DiscordBot (https://github.com/tenant-mcp/tenant, 1.0)"

type httpDoer interface {
	Do(*http.Request) (*http.Response, error)
}

type Config struct {
	Token   string
	BaseURL string
	HTTP    httpDoer
}

type Service struct {
	a *api
}

func Open(cfg Config) (*Service, error) {
	tok := strings.TrimSpace(cfg.Token)
	if tok == "" {
		return nil, fmt.Errorf("discord: bot token required (--discord-bot-token or $DISCORD_BOT_TOKEN)")
	}
	base := cfg.BaseURL
	if base == "" {
		base = defaultBaseURL
	}
	h := cfg.HTTP
	if h == nil {
		h = http.DefaultClient
	}
	return &Service{a: &api{http: h, base: strings.TrimRight(base, "/"), token: tok}}, nil
}

type api struct {
	http  httpDoer
	base  string
	token string
}

type apiError struct {
	Status     int
	DiscordErr int
	Message    string
	RetryAfter time.Duration
}

func (e *apiError) Error() string {
	if e.RetryAfter > 0 {
		return fmt.Sprintf("discord %d: %s (rate-limited; retry after %s)", e.Status, e.Message, e.RetryAfter)
	}
	if e.DiscordErr != 0 {
		return fmt.Sprintf("discord %d (code %d): %s", e.Status, e.DiscordErr, e.Message)
	}
	return fmt.Sprintf("discord %d: %s", e.Status, e.Message)
}

func (a *api) do(ctx context.Context, method, path string, q url.Values, body any, out any) error {
	u := a.base + path
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	var bodyR io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return fmt.Errorf("discord: marshal body: %w", err)
		}
		bodyR = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, u, bodyR)
	if err != nil {
		return fmt.Errorf("discord: build request: %w", err)
	}
	req.Header.Set("Authorization", "Bot "+a.token)
	req.Header.Set("User-Agent", userAgent)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := a.http.Do(req)
	if err != nil {
		return fmt.Errorf("discord: %s %s: %w", method, path, err)
	}
	defer resp.Body.Close()
	rawBody, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		if out == nil || len(rawBody) == 0 {
			return nil
		}
		if err := json.Unmarshal(rawBody, out); err != nil {
			return fmt.Errorf("discord: decode response: %w", err)
		}
		return nil
	}
	ae := &apiError{Status: resp.StatusCode}
	var dErr struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	}
	_ = json.Unmarshal(rawBody, &dErr)
	ae.DiscordErr = dErr.Code
	ae.Message = dErr.Message
	if ae.Message == "" {
		ae.Message = http.StatusText(resp.StatusCode)
	}
	if resp.StatusCode == http.StatusTooManyRequests {
		if ra := resp.Header.Get("Retry-After"); ra != "" {
			if secs, err := strconv.ParseFloat(ra, 64); err == nil {
				ae.RetryAfter = time.Duration(secs * float64(time.Second))
			}
		}
		resource, _, _ := strings.Cut(strings.TrimPrefix(path, "/"), "/")
		RateLimited.Log(ctx, "method", method, "resource", resource, "retry_after", ae.RetryAfter)
	}
	return ae
}
