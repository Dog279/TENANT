package dashboard

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/chromedp"
)

type shrinkingAgents struct {
	mu sync.Mutex
	*fakeAgents
}

func (f *shrinkingAgents) Agents() ([]AgentProfileView, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.rows), nil
}

func (f *shrinkingAgents) Add(n, p, m, d string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.fakeAgents.Add(n, p, m, d)
}

func (f *shrinkingAgents) Remove(n string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.rows = slices.DeleteFunc(f.rows, func(a AgentProfileView) bool { return a.Name == n })
	return f.fakeAgents.Remove(n)
}

func (f *shrinkingAgents) changes() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.fakeAgents.changes()
}

func TestV2PagesInlineInChrome(t *testing.T) {
	s := harnessServer(t, Config{Addr: "127.0.0.1:0", Auth: GenerateToken()}, populated, nil)
	fs, fr := s.safety.(*fakeSafety), s.research.(*fakeResearch)
	fa := &shrinkingAgents{fakeAgents: s.agents.(*fakeAgents)}
	s.SetAgents(fa)
	ctx, srv := chromeSignedIn(t, s, 390, 844, "/safety")

	wait := chromedp.WithPollingTimeout(6 * time.Second)
	shot := func(name string) chromedp.Action {
		return chromedp.ActionFunc(func(ctx context.Context) error {
			dir := os.Getenv("TENANT_UI_SCREENSHOT")
			if dir == "" {
				return nil
			}
			var png []byte
			if err := chromedp.CaptureScreenshot(&png).Do(ctx); err != nil {
				return err
			}
			return os.WriteFile(filepath.Join(dir, "v2pages-390-"+name+".png"), png, 0o644)
		})
	}
	doubleTap := func(sel string) chromedp.Action {
		return chromedp.Tasks{tapsOpen, tapTwice(`(r => [r.right - 10, r.top + r.height / 2])(document.querySelector(` + strconv.Quote(sel) + `).getBoundingClientRect())`)}
	}

	var before []float64
	var row string
	err := run(ctx,
		visit(srv.URL+"/safety"),
		markPlace(`#perm-sandbox`, `#perm-sandbox`, &before),
		doubleTap(`#perm-sandbox form:has(button[value="deny"]) button`),
		toastSays("ok", "Leave the sandbox: your agent can't do this now."),
		tapsOpen,
		shot("safety"),
		stayed(t, "Deny", `#perm-sandbox`, &before),
		chromedp.Text(`#perm-sandbox`, &row, chromedp.ByQuery),
	)
	if err != nil {
		t.Fatalf("Deny: %v", err)
	}
	if !strings.Contains(row, "Can't run a command outside the safety box after the box stopped it. It won't ask.") || strings.Contains(row, "New") {
		t.Errorf("the row doesn't show its new mode: %q", row)
	}
	if c := fs.called(); !slices.Equal(c, []string{"dashboard|sandbox|deny"}) {
		t.Errorf("a double tap on Deny sent %q, want one deny", c)
	}

	name, above := longName(11), `#agent-`+longName(10)
	var typed string
	err = run(ctx,
		visit(srv.URL+"/agents"),
		markPlace(`#agent-`+name, above, &before),
		chromedp.Click(`#agent-`+name+` details.confirm-step > summary`, chromedp.ByQuery),
		tapsOpen,
		chromedp.Click(`#agent-`+name+` details[open] .confirm-box button`, chromedp.ByQuery),
		toastSays("ok", "Removed "+name+"."),
		chromedp.WaitNotPresent(`#agent-`+name, chromedp.ByQuery),
		shot("helpers"),
		stayed(t, "Remove", above, &before),
		chromedp.SendKeys(`form[action="/agents/add"] input[name=name]`, "newhelper", chromedp.ByQuery),
		markPlace(`form[action="/agents/add"] button`, `form[action="/agents/add"] button`, &before),
		doubleTap(`form[action="/agents/add"] button`),
		toastSays("ok", "Added newhelper."),
		tapsOpen,
		stayed(t, "Add sub-agent", `form[action="/agents/add"] button`, &before),
		chromedp.Value(`form[action="/agents/add"] input[name=name]`, &typed, chromedp.ByQuery),
	)
	if err != nil {
		t.Fatalf("Helpers: %v", err)
	}
	if c := fa.changes(); len(c) != 2 || c[0] != "Remove|"+name || !strings.HasPrefix(c[1], "Add|newhelper|") || typed != "" {
		t.Errorf("calls %q and %q left in the name box; want one Remove, one Add and an empty box", c, typed)
	}

	var question string
	var afterDelete []string
	err = run(ctx,
		chromedp.ActionFunc(func(ctx context.Context) error {
			_, err := page.AddScriptToEvaluateOnNewDocument(`document.addEventListener('datastar-fetch', e => e.detail.type === 'datastar-patch-elements' && e.detail.el.matches('.research-wrap') && (window.__fed = true))`).Do(ctx)
			return err
		}),
		visit(srv.URL+"/research"),
		chromedp.Poll(`window.__fed === true`, nil, wait),
		chromedp.WaitVisible(`#research-live .research-run`, chromedp.ByQuery),
		markPlace(`.research-row:has(input[value="r-6"])`, `.research-row:has(input[value="r-5"])`, &before),
		chromedp.Click(`.research-row:has(input[value="r-6"]) details.confirm-step > summary`, chromedp.ByQuery),
		tapsOpen,
		doubleTap(`.research-row:has(input[value="r-6"]) details[open] .confirm-box button`),
		toastSays("ok", "Deleted from the list."),
		tapsOpen,
		chromedp.ActionFunc(func(context.Context) error { afterDelete = fr.called(); return nil }),
		chromedp.WaitNotPresent(`input[value="r-6"]`, chromedp.ByQuery),
		shot("research"),
		stayed(t, "Delete", `.research-row:has(input[value="r-5"])`, &before),
		doubleTap(`.research-row:has(input[value="r-8"]) form[action="/research/replay"] button`),
		toastSays("ok", "Running it again with the current model."),
		tapsOpen,
		chromedp.ActionFunc(func(context.Context) error {
			fr.set(ResearchLiveView{Phase: "writing", Running: true, Question: longName(0), Elapsed: "5 min"})
			return nil
		}),
		chromedp.Poll(`document.getElementById('research-live').textContent.includes('Writing the report')`, nil, wait),
		chromedp.SendKeys(`textarea[name=question]`, "What is new?", chromedp.ByQuery),
		tapsOpen,
		chromedp.Click(`form[action="/research/start"] button`, chromedp.ByQuery),
		toastSays("ok", "Research started."),
		chromedp.Value(`textarea[name=question]`, &question, chromedp.ByQuery),
	)
	if err != nil {
		t.Fatalf("Research: %v", err)
	}
	if !slices.Equal(afterDelete, []string{"delete r-6"}) {
		t.Errorf("a double tap on Yes, delete sent %q, want the delete alone", afterDelete)
	}
	if c := fr.called(); !slices.Equal(c, []string{"delete r-6", "replay r-8", `start "What is new?" false`}) || question != "" {
		t.Errorf("calls %q and %q left in the question box; want one each and an empty box", c, question)
	}
}
