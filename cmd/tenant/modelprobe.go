package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	neturl "net/url"
	"strings"
	"time"
)

type servedModel struct {
	ID     string
	MaxLen int
}

func fetchModels(ctx context.Context, base, apiKey string) ([]servedModel, error) {
	trimmed := strings.TrimRight(base, "/")
	models, err := fetchModelsAt(ctx, trimmed+"/v1/models", apiKey)
	if err == nil {
		return models, nil
	}
	if !isHTTP404(err) {
		return nil, err
	}
	models, err2 := fetchModelsAt(ctx, trimmed+"/models", apiKey)
	if err2 == nil {
		return models, nil
	}
	if isHTTP404(err2) {
		return nil, fmt.Errorf("models list 404 at both %s/v1/models and %s/models", trimmed, trimmed)
	}
	return nil, err2
}

func isHTTP404(err error) bool {
	return err != nil && strings.Contains(err.Error(), "HTTP 404")
}

const anthropicModelsAPIVersion = "2023-06-01"

func setProviderAuth(req *http.Request, rawURL, apiKey string) {
	if apiKey == "" {
		return
	}
	if isAnthropicEndpoint(rawURL) {
		req.Header.Set("x-api-key", apiKey)
		req.Header.Set("anthropic-version", anthropicModelsAPIVersion)
		return
	}
	req.Header.Set("Authorization", "Bearer "+apiKey)
}

func isAnthropicEndpoint(rawURL string) bool {
	u, err := neturl.Parse(rawURL)
	if err != nil {
		return false
	}
	h := strings.ToLower(u.Hostname())
	return h == "api.anthropic.com" || strings.HasSuffix(h, ".anthropic.com")
}

func fetchModelsAt(ctx context.Context, url, apiKey string) ([]servedModel, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	setProviderAuth(req, url, apiKey)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("HTTP %d from %s", resp.StatusCode, url)
	}
	var out struct {
		Data []struct {
			ID          string `json:"id"`
			MaxModelLen int    `json:"max_model_len"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, err
	}
	models := make([]servedModel, 0, len(out.Data))
	for _, d := range out.Data {
		if d.ID != "" {
			models = append(models, servedModel{ID: d.ID, MaxLen: d.MaxModelLen})
		}
	}
	return models, nil
}

func servedModelFor(pk providerKind, endpoint, apiKey, want string) (servedModel, bool) {
	if !pk.Local || pk.Backend != "vllm" || strings.TrimSpace(endpoint) == "" {
		return servedModel{}, false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	ms, err := fetchModels(ctx, endpoint, apiKey)
	if err != nil {
		return servedModel{}, false
	}
	return pickServed(ms, want)
}

func pickServed(ms []servedModel, want string) (servedModel, bool) {
	if len(ms) == 0 {
		return servedModel{}, false
	}
	if want == "" {
		return ms[0], true
	}
	for _, m := range ms {
		if m.ID == want {
			return m, true
		}
	}
	for _, m := range ms {
		if strings.EqualFold(m.ID, want) {
			return m, true
		}
	}
	return servedModel{}, false
}

func fetchModelIDs(ctx context.Context, base, apiKey string) ([]string, error) {
	models, err := fetchModels(ctx, base, apiKey)
	if err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(models))
	for _, m := range models {
		ids = append(ids, m.ID)
	}
	return ids, nil
}

const embedSetupHint = `╔══════════════════════════════════════════════════════════════════════╗
║  EMBEDDINGS DOWN — SEMANTIC MEMORY IS DISABLED                         ║
╚══════════════════════════════════════════════════════════════════════╝
Embedding server unreachable at %s.

This is NOT optional plumbing. Without it, Tenant falls back to a hash
stand-in: real vector recall is OFF, so the agent CANNOT meaningfully
search past episodes, recall stored facts, or surface relevant memories.
It will run, but it is effectively amnesiac. Fix this before relying on it.

Fix (Ollama — recommended):
  1. install Ollama       → https://ollama.com/download
  2. pull the model       → ollama pull %s
  3. ensure it's running  → ollama serve   (listens on :11434)
Or point elsewhere:       --embed-endpoint http://HOST:PORT --embed-model NAME
Or accept it explicitly:  --backend echo   (offline dev; no real memory)`
