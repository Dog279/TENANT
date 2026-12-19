package web

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

type SearchResult struct {
	Title, URL, Snippet string
}

type Searcher interface {
	Name() string
	Search(ctx context.Context, query string, k int) ([]SearchResult, error)
}

func NewSearcher(cfg Config) Searcher {
	guard := cfg.guard
	if guard == nil {
		guard = newEgressGuard(cfg)
	}
	httpClient := guardedHTTPClient(guard, 15*time.Second)
	httpClient.Transport = Events.Observe(httpClient.Transport)
	if k := strings.TrimSpace(cfg.tavilyKey()); k != "" {
		return &tavilySearcher{key: k, http: httpClient}
	}
	if k := strings.TrimSpace(cfg.braveKey()); k != "" {
		return &braveSearcher{key: k, http: httpClient}
	}
	return &ddgSearcher{http: httpClient}
}

const braveEndpoint = "https://api.search.brave.com/res/v1/web/search"

func HandleSearch(ctx context.Context, cfg Config, argsJSON json.RawMessage) (string, bool, error) {
	var a struct {
		Query string `json:"query"`
		K     int    `json:"k"`
	}
	if err := json.Unmarshal(argsJSON, &a); err != nil {
		return "invalid arguments: " + err.Error(), true, nil
	}
	q := strings.TrimSpace(a.Query)
	if q == "" {
		return "query is required", true, nil
	}
	k := a.K
	if k <= 0 || k > 25 {
		k = 8
	}
	s := NewSearcher(cfg)
	results, err := s.Search(ctx, q, k)
	if err != nil {
		return fmt.Sprintf("web_search (%s) failed: %v", s.Name(), err), true, nil
	}
	if len(results) == 0 {
		return fmt.Sprintf("web_search (%s) returned no results for %q", s.Name(), q), false, nil
	}
	return FormatSearchResults(s.Name(), q, results), false, nil
}

func FormatSearchResults(engine, query string, results []SearchResult) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%d result(s) from %s for %q:\n", len(results), engine, query)
	for i, r := range results {
		fmt.Fprintf(&b, "%d. %s — %s\n", i+1, strings.TrimSpace(r.Title), r.URL)
		if s := strings.TrimSpace(r.Snippet); s != "" {
			fmt.Fprintf(&b, "   %s\n", s)
		}
	}
	return strings.TrimRight(b.String(), "\n")
}

type ddgSearcher struct{ http *http.Client }

func (ddgSearcher) Name() string { return "duckduckgo" }

func (s *ddgSearcher) Search(ctx context.Context, query string, k int) ([]SearchResult, error) {
	endpoint := "https://html.duckduckgo.com/html/?q=" + url.QueryEscape(query)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Safari/537.36")
	req.Header.Set("Accept-Language", "en-US,en;q=0.9")
	resp, err := s.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("HTTP %d from DuckDuckGo", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, err
	}
	return parseDDGResults(string(body), k), nil
}

var (
	ddgTitleRE   = regexp.MustCompile(`(?s)<a[^>]*class="[^"]*result__a[^"]*"[^>]*href="([^"]+)"[^>]*>(.*?)</a>`)
	ddgSnippetRE = regexp.MustCompile(`(?s)<a[^>]*class="[^"]*result__snippet[^"]*"[^>]*>(.*?)</a>`)
	htmlTagRE    = regexp.MustCompile(`<[^>]*>`)
	htmlWSRE     = regexp.MustCompile(`\s+`)
)

func parseDDGResults(html string, k int) []SearchResult {
	titles := ddgTitleRE.FindAllStringSubmatch(html, -1)
	snippets := ddgSnippetRE.FindAllStringSubmatch(html, -1)
	out := make([]SearchResult, 0, len(titles))
	for i, m := range titles {
		if len(out) >= k {
			break
		}
		realURL := decodeDDGHref(m[1])
		if realURL == "" {
			continue
		}
		title := stripTags(m[2])
		snippet := ""
		if i < len(snippets) {
			snippet = stripTags(snippets[i][1])
		}
		out = append(out, SearchResult{Title: title, URL: realURL, Snippet: snippet})
	}
	return out
}

func decodeDDGHref(href string) string {
	if strings.HasPrefix(href, "//") {
		href = "https:" + href
	}
	u, err := url.Parse(href)
	if err != nil {
		return ""
	}
	if dest := u.Query().Get("uddg"); dest != "" {
		if d, derr := url.QueryUnescape(dest); derr == nil {
			return d
		}
		return dest
	}
	if u.Scheme == "http" || u.Scheme == "https" {
		return u.String()
	}
	return ""
}

func stripTags(s string) string {
	s = htmlTagRE.ReplaceAllString(s, "")
	s = htmlWSRE.ReplaceAllString(s, " ")
	s = strings.NewReplacer("&amp;", "&", "&lt;", "<", "&gt;", ">", "&quot;", `"`, "&#39;", "'", "&nbsp;", " ").Replace(s)
	return strings.TrimSpace(s)
}

type braveSearcher struct {
	key  string
	http *http.Client
}

func (braveSearcher) Name() string { return "brave" }

func (s *braveSearcher) Search(ctx context.Context, query string, k int) ([]SearchResult, error) {
	return s.search(ctx, query, k, braveEndpoint)
}

func (s *braveSearcher) search(ctx context.Context, query string, k int, endpoint string) ([]SearchResult, error) {
	full := endpoint + "?count=" + strconv.Itoa(k) +
		"&q=" + url.QueryEscape(query) + "&safesearch=moderate"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, full, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("X-Subscription-Token", s.key)
	resp, err := s.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == 401 || resp.StatusCode == 403 {
		return nil, fmt.Errorf("HTTP %d (check BRAVE_SEARCH_API_KEY)", resp.StatusCode)
	}
	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("HTTP %d from Brave", resp.StatusCode)
	}
	return parseBraveResults(resp.Body, k)
}

func parseBraveResults(r io.Reader, k int) ([]SearchResult, error) {
	var raw struct {
		Web struct {
			Results []struct {
				Title       string `json:"title"`
				URL         string `json:"url"`
				Description string `json:"description"`
			} `json:"results"`
		} `json:"web"`
	}
	if err := json.NewDecoder(r).Decode(&raw); err != nil {
		return nil, fmt.Errorf("decode brave response: %w", err)
	}
	out := make([]SearchResult, 0, len(raw.Web.Results))
	for _, r := range raw.Web.Results {
		if len(out) >= k {
			break
		}
		out = append(out, SearchResult{
			Title:   stripTags(r.Title),
			URL:     r.URL,
			Snippet: stripTags(r.Description),
		})
	}
	return out, nil
}

const tavilyEndpoint = "https://api.tavily.com/search"

type tavilySearcher struct {
	key  string
	http *http.Client
}

func (tavilySearcher) Name() string { return "tavily" }

func (s *tavilySearcher) Search(ctx context.Context, query string, k int) ([]SearchResult, error) {
	return s.search(ctx, query, k, tavilyEndpoint)
}

func (s *tavilySearcher) search(ctx context.Context, query string, k int, endpoint string) ([]SearchResult, error) {
	if k > 20 {
		k = 20
	}
	body, err := json.Marshal(map[string]any{
		"query":        query,
		"max_results":  k,
		"search_depth": "basic",
	})
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+s.key)
	resp, err := s.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == 401 || resp.StatusCode == 403 {
		return nil, fmt.Errorf("HTTP %d (check TAVILY_API_KEY)", resp.StatusCode)
	}
	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("HTTP %d from Tavily", resp.StatusCode)
	}
	return parseTavilyResults(resp.Body, k)
}

func parseTavilyResults(r io.Reader, k int) ([]SearchResult, error) {
	var raw struct {
		Results []struct {
			Title   string `json:"title"`
			URL     string `json:"url"`
			Content string `json:"content"`
		} `json:"results"`
	}
	if err := json.NewDecoder(r).Decode(&raw); err != nil {
		return nil, fmt.Errorf("decode tavily response: %w", err)
	}
	out := make([]SearchResult, 0, len(raw.Results))
	for _, r := range raw.Results {
		if len(out) >= k {
			break
		}
		out = append(out, SearchResult{
			Title:   stripTags(r.Title),
			URL:     r.URL,
			Snippet: stripTags(r.Content),
		})
	}
	return out, nil
}
