package web

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"tenant/internal/fsperm"
	"tenant/internal/model"
)

type ActionClass int

const (
	ClassRead ActionClass = iota
	ClassInteract
	ClassTransact
)

type Policy struct {
	AllowInteract bool
	Confirm       func(ctx context.Context, action, detail string) bool
}

func (p Policy) gate(ctx context.Context, class ActionClass, action, detail string) error {
	switch class {
	case ClassRead:
		return nil
	case ClassInteract:
		if p.AllowInteract {
			return nil
		}
		if p.Confirm != nil && p.Confirm(ctx, "web_interact", action+": "+detail) {
			return nil
		}
		return fmt.Errorf("blocked: interaction (%s) is disabled by policy", action)
	case ClassTransact:
		if p.Confirm != nil && p.Confirm(ctx, "web_transact", action+": "+detail) {
			return nil
		}
		return fmt.Errorf("blocked: %s is an irreversible/financial action and was not confirmed "+
			"(transact actions require explicit approval — this is a safety boundary, not a bug)", action)
	default:
		return fmt.Errorf("blocked: unknown action class for %s", action)
	}
}

type Dispatcher struct {
	br      browser
	guard   *egressGuard
	policy  Policy
	shotDir string
	cfg     Config

	lastURL  string
	lastText string
}

func NewDispatcher(s *Session, policy Policy, shotDir string) *Dispatcher {
	var (
		br  browser
		cfg Config
	)
	if s != nil {
		br = s.browser()
		cfg = s.Config()
	}
	return &Dispatcher{br: br, guard: cfg.guard, policy: policy, shotDir: shotDir, cfg: cfg}
}

func (d *Dispatcher) Tools() []model.ToolSpec {
	obj := func(props string, req ...string) json.RawMessage {
		r := ""
		for i, x := range req {
			if i > 0 {
				r += ","
			}
			r += `"` + x + `"`
		}
		return json.RawMessage(`{"type":"object","properties":{` + props + `},"required":[` + r + `]}`)
	}
	tools := []model.ToolSpec{
		{Name: "web_search", Description: "Search the live web for a query. Returns the top K results as a numbered list of {title, url, snippet}. Use this to DISCOVER URLs to read — then web_navigate into the most promising ones and web_read their content. Backed by DuckDuckGo by default; Tavily or Brave when an API key is configured.",
			Parameters: obj(`"query":{"type":"string"},"k":{"type":"integer","description":"number of results (default 8, max 25)"}`, "query")},
		{Name: "web_navigate", Description: "Load a URL in the browser and return the page title. Use before reading.",
			Parameters: obj(`"url":{"type":"string","description":"absolute http(s) URL"}`, "url")},
		{Name: "web_read", Description: "Return the visible text of the current page (what a user would see).",
			Parameters: obj(``)},
		{Name: "web_find", Description: "Find page text containing a query string. Returns matching snippets.",
			Parameters: obj(`"query":{"type":"string"}`, "query")},
		{Name: "web_links", Description: "List the links on the current page (text + href).",
			Parameters: obj(``)},
		{Name: "web_screenshot", Description: "Capture a screenshot of the current page; returns the file path.",
			Parameters: obj(``)},
		{Name: "web_click", Description: "Click an element. Locator = its visible text (preferred — e.g. \"Sign in\") or a CSS selector. Dangerous clicks (buy/checkout/pay/delete/login) require transact approval.",
			Parameters: obj(`"locator":{"type":"string","description":"visible text or CSS selector"}`, "locator"), Gated: true},
		{Name: "web_fill", Description: "Type a value into an input/textarea. Locator = its label/placeholder/name or a CSS selector. The value is never echoed back (privacy).",
			Parameters: obj(`"locator":{"type":"string"},"value":{"type":"string"}`, "locator", "value"), Gated: true},
		{Name: "web_select", Description: "Choose an option in a <select> dropdown by its visible label or value.",
			Parameters: obj(`"locator":{"type":"string"},"option":{"type":"string"}`, "locator", "option"), Gated: true},
	}
	for i := range tools {
		switch tools[i].Name {
		case "web_search", "web_navigate", "web_click", "web_fill", "web_select":
			tools[i].Outbound = true
		}
	}
	return tools
}

var dangerWords = []string{
	"buy", "purchase", "checkout", "check out", "pay", "payment",
	"place order", "order now", "confirm order", "complete purchase",
	"submit payment", "add card", "subscribe", "upgrade plan",
	"delete", "remove", "deactivate", "close account", "cancel subscription",
	"sign in", "signin", "log in", "login", "sign up", "signup",
	"authorize", "authorise", "grant access", "transfer", "send money",
}

func classifyClick(elemText string) (ActionClass, string) {
	t := strings.ToLower(strings.TrimSpace(elemText))
	for _, w := range dangerWords {
		if strings.Contains(t, w) {
			return ClassTransact, w
		}
	}
	return ClassInteract, ""
}

func (d *Dispatcher) Dispatch(ctx context.Context, call model.ToolCall) (string, bool, error) {
	switch call.Name {
	case "web_search":
		return HandleSearch(ctx, d.cfg, call.Arguments)
	case "web_navigate":
		return d.navigate(ctx, call.Arguments)
	case "web_read":
		return d.read(ctx)
	case "web_find":
		return d.find(ctx, call.Arguments)
	case "web_links":
		return d.links(ctx)
	case "web_screenshot":
		return d.screenshot(ctx)
	case "web_click":
		return d.click(ctx, call.Arguments)
	case "web_fill":
		return d.fill(ctx, call.Arguments)
	case "web_select":
		return d.selectOpt(ctx, call.Arguments)
	default:
		return "unknown web tool: " + call.Name, true, nil
	}
}

func (d *Dispatcher) click(ctx context.Context, args json.RawMessage) (string, bool, error) {
	var a struct {
		Locator string `json:"locator"`
	}
	if err := json.Unmarshal(args, &a); err != nil {
		return "invalid arguments: " + err.Error(), true, nil
	}
	if strings.TrimSpace(a.Locator) == "" {
		return "locator is required", true, nil
	}
	loc, err := d.br.Locate(ctx, a.Locator)
	if err != nil {
		return "locate failed: " + err.Error(), true, nil
	}
	if !loc.Found {
		return fmt.Sprintf("no clickable element matched %q (try its exact visible text, or a CSS selector)", a.Locator), true, nil
	}
	class, danger := classifyClick(loc.Text)
	detail := fmt.Sprintf("click %q (%s)", loc.Text, loc.Tag)
	if class == ClassTransact {
		detail = fmt.Sprintf("IRREVERSIBLE click %q — matched %q", loc.Text, danger)
	}
	if err := d.policy.gate(ctx, class, "web_click", detail); err != nil {
		return err.Error(), true, nil
	}
	newURL, err := d.br.Click(ctx, a.Locator)
	if err != nil {
		return "click failed: " + err.Error(), true, nil
	}
	if newURL == "" {
		return fmt.Sprintf("clicked %q (page did not navigate)", loc.Text), false, nil
	}
	d.lastURL, d.lastText = newURL, ""
	return fmt.Sprintf("clicked %q — now at %s", loc.Text, newURL), false, nil
}

func (d *Dispatcher) fill(ctx context.Context, args json.RawMessage) (string, bool, error) {
	var a struct {
		Locator string `json:"locator"`
		Value   string `json:"value"`
	}
	if err := json.Unmarshal(args, &a); err != nil {
		return "invalid arguments: " + err.Error(), true, nil
	}
	if strings.TrimSpace(a.Locator) == "" {
		return "locator is required", true, nil
	}
	if err := d.policy.gate(ctx, ClassInteract, "web_fill", "fill "+a.Locator); err != nil {
		return err.Error(), true, nil
	}
	if err := d.br.Fill(ctx, a.Locator, a.Value); err != nil {
		return "fill failed: " + err.Error(), true, nil
	}
	return fmt.Sprintf("filled %q (%d chars)", a.Locator, len(a.Value)), false, nil
}

func (d *Dispatcher) selectOpt(ctx context.Context, args json.RawMessage) (string, bool, error) {
	var a struct {
		Locator string `json:"locator"`
		Option  string `json:"option"`
	}
	if err := json.Unmarshal(args, &a); err != nil {
		return "invalid arguments: " + err.Error(), true, nil
	}
	if strings.TrimSpace(a.Locator) == "" || strings.TrimSpace(a.Option) == "" {
		return "locator and option are required", true, nil
	}
	if err := d.policy.gate(ctx, ClassInteract, "web_select", fmt.Sprintf("select %q in %s", a.Option, a.Locator)); err != nil {
		return err.Error(), true, nil
	}
	if err := d.br.Select(ctx, a.Locator, a.Option); err != nil {
		return "select failed: " + err.Error(), true, nil
	}
	return fmt.Sprintf("selected %q in %q", a.Option, a.Locator), false, nil
}

func (d *Dispatcher) navigate(ctx context.Context, args json.RawMessage) (string, bool, error) {
	var a struct {
		URL string `json:"url"`
	}
	if err := json.Unmarshal(args, &a); err != nil {
		return "invalid arguments: " + err.Error(), true, nil
	}
	u, err := validateURL(a.URL)
	if err != nil {
		return err.Error(), true, nil
	}
	if d.guard != nil {
		u, err = d.guard.ValidateURL(ctx, u)
		if err != nil {
			return err.Error(), true, nil
		}
	}
	if err := d.policy.gate(ctx, ClassRead, "navigate", u); err != nil {
		return err.Error(), true, nil
	}
	d.lastURL, d.lastText = u, ""
	title, err := d.br.Navigate(ctx, u)
	if err == nil {
		return fmt.Sprintf("loaded %q\ntitle: %s", u, title), false, nil
	}
	if d.cfg.ReaderEnabled {
		if txt, rerr := fetchViaReader(ctx, d.cfg, u); rerr == nil && strings.TrimSpace(txt) != "" {
			d.lastText = txt
			return fmt.Sprintf("loaded %q via reader fallback (the browser was blocked or timed out) — call web_read to read it.", u), false, nil
		}
	}
	return "navigation failed: " + err.Error(), true, nil
}

func (d *Dispatcher) read(ctx context.Context) (string, bool, error) {
	if err := d.policy.gate(ctx, ClassRead, "read", ""); err != nil {
		return err.Error(), true, nil
	}
	if strings.TrimSpace(d.lastText) != "" {
		return capText(d.lastText), false, nil
	}
	txt, err := d.br.Text(ctx)
	if err == nil && !looksBlocked(txt) {
		return capText(txt), false, nil
	}
	if d.cfg.ReaderEnabled {
		target := d.lastURL
		if target == "" {
			target, _ = d.br.CurrentURL(ctx)
		}
		if target != "" {
			if rtxt, rerr := fetchViaReader(ctx, d.cfg, target); rerr == nil && strings.TrimSpace(rtxt) != "" {
				d.lastText = rtxt
				return capText(rtxt), false, nil
			}
		}
	}
	if err != nil {
		return "read failed: " + err.Error(), true, nil
	}
	if strings.TrimSpace(txt) == "" {
		return "(page has no visible text — try web_screenshot, or the page may not have loaded)", false, nil
	}
	return capText(txt), false, nil
}

func capText(s string) string {
	const limit = 8000
	s = strings.TrimSpace(s)
	if len(s) > limit {
		return s[:limit] + "\n…[truncated; use web_find to locate specifics]"
	}
	return s
}

func (d *Dispatcher) find(ctx context.Context, args json.RawMessage) (string, bool, error) {
	var a struct {
		Query string `json:"query"`
	}
	if err := json.Unmarshal(args, &a); err != nil {
		return "invalid arguments: " + err.Error(), true, nil
	}
	if strings.TrimSpace(a.Query) == "" {
		return "query is required", true, nil
	}
	if err := d.policy.gate(ctx, ClassRead, "find", a.Query); err != nil {
		return err.Error(), true, nil
	}
	matches, err := d.br.Find(ctx, a.Query)
	if err != nil {
		return "find failed: " + err.Error(), true, nil
	}
	if len(matches) == 0 {
		return fmt.Sprintf("no matches for %q on this page", a.Query), false, nil
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%d match(es) for %q:\n", len(matches), a.Query)
	for i, m := range matches {
		fmt.Fprintf(&b, "%d. %s\n", i+1, m)
	}
	return strings.TrimRight(b.String(), "\n"), false, nil
}

func (d *Dispatcher) links(ctx context.Context) (string, bool, error) {
	if err := d.policy.gate(ctx, ClassRead, "links", ""); err != nil {
		return err.Error(), true, nil
	}
	links, err := d.br.Links(ctx)
	if err != nil {
		return "links failed: " + err.Error(), true, nil
	}
	if len(links) == 0 {
		return "no links on this page", false, nil
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%d link(s):\n", len(links))
	for i, l := range links {
		t := l.Text
		if t == "" {
			t = "(no text)"
		}
		fmt.Fprintf(&b, "%d. %s -> %s\n", i+1, t, l.Href)
	}
	return strings.TrimRight(b.String(), "\n"), false, nil
}

func (d *Dispatcher) screenshot(ctx context.Context) (string, bool, error) {
	if err := d.policy.gate(ctx, ClassRead, "screenshot", ""); err != nil {
		return err.Error(), true, nil
	}
	cur, _ := d.br.CurrentURL(ctx)
	if err := fsperm.MkdirAll(d.shotDir); err != nil {
		return "screenshot dir error: " + err.Error(), true, nil
	}
	path := filepath.Join(d.shotDir, fmt.Sprintf("web-%d.png", time.Now().UnixNano()))
	if err := d.br.Screenshot(ctx, path); err != nil {
		return "screenshot failed: " + err.Error(), true, nil
	}
	path = nameByContent(path)
	if view, ok := screenshotView(path); ok {
		model.AttachImage(ctx, view, "screenshot of "+hostOf(cur)+" (top of page)")
	}
	return fmt.Sprintf("screenshot of %s saved to %s", cur, path), false, nil
}
