package dashboard

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/chromedp/cdproto/emulation"
	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"
)

const (
	ovSlidesJS = `(() => {
  window.slides = [];
  document.querySelector('.ov-thumb').addEventListener('transitionend', e => e.propertyName === 'transform' && window.slides.push(Math.round(e.elapsedTime * 1000)));
})()`
	ovBusyJS = `document.querySelector('.ov-pick').getAnimations({subtree: true}).length > 0`
)

func ovOption(key string) string { return `.ov-range label:has([value="` + key + `"])` }

func ovShows(key, tokens string) string {
	return `(() => {
  const at = e => e.getBoundingClientRect(), thumb = document.querySelector('.ov-thumb'), on = document.querySelector('.ov-range label:has(:checked)');
  return on.firstElementChild.value === '` + key + `' && Math.abs(at(thumb).left - at(on).left) < 1 && Math.abs(at(thumb).right - at(on).right) < 1 &&
    document.querySelector('#range-tiles .stat-value').textContent === '` + tokens + `' && document.getElementById('range-tiles').dataset.range === '` + key + `' &&
    location.search === '?range=` + key + `';
})()`
}

func untilLoadedJS(js string) chromedp.Action {
	return chromedp.ActionFunc(func(ctx context.Context) error {
		var err error
		for range 200 {
			there := false
			ectx, cancel := context.WithTimeout(ctx, time.Second)
			err = run(ectx, chromedp.Evaluate(js+` && document.readyState === 'complete'`, &there))
			cancel()
			if err == nil && there {
				return nil
			}
			if ctx.Err() != nil {
				return ctx.Err()
			}
			time.Sleep(50 * time.Millisecond)
		}
		return fmt.Errorf("no loaded page where %s (last answer: %v)", js, err)
	})
}

func TestOverviewRangeSwitchInChrome(t *testing.T) {
	month := ovSince(30, ovNow)
	held, release := make(chan struct{}, 1), make(chan struct{})
	hold := make(chan bool, 1)
	letGo := sync.OnceFunc(func() { close(release) })
	var drop atomic.Bool
	s := New(Config{Addr: "127.0.0.1:0", Auth: GenerateToken()}, nil, nil, nil, nil, nil)
	s.usageNow = func() time.Time { return ovNow }
	s.SetUsage(func(_ context.Context, since time.Time) ([]UsageRun, error) {
		if drop.Load() {
			panic(http.ErrAbortHandler)
		}
		if since.Equal(month) {
			select {
			case <-hold:
				held <- struct{}{}
				<-release
			default:
			}
		}
		return ovRuns(), nil
	}, func() (float64, float64) { return 3, 15 })
	ctx, srv := chromeSignedIn(t, s, 390, 844, "/tools")
	t.Cleanup(letGo)
	step := func(what string, actions ...chromedp.Action) {
		t.Helper()
		sctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		if err := run(sctx, actions...); err != nil {
			var now string
			nctx, stop := context.WithTimeout(ctx, 5*time.Second)
			defer stop()
			_ = run(nctx, chromedp.Evaluate(`location.href + ' ' + document.readyState + ' leaving ' + window.leaving + ' ' + (document.querySelector('.ov-top')?.outerHTML || '') + JSON.stringify([...document.querySelectorAll('.ov-thumb, .ov-range label')].map(e => [e.getBoundingClientRect().left, e.getBoundingClientRect().right])) + (document.getElementById('range-tiles')?.outerHTML || '').slice(0, 300)`, &now))
			t.Fatalf("%s: %v\n%s", what, err, now)
		}
	}
	var at []float64
	var entries, after int
	var slides []int
	var ring string

	step("the page", emulation.SetEmulatedMedia().WithFeatures([]*emulation.MediaFeature{{Name: "prefers-reduced-motion", Value: "no-preference"}}), chromedp.Navigate(srv.URL+"/"), untilJS(datastarUpJS), untilJS(`document.querySelector('#range-tiles .stat-value').textContent === '335K'`),
		chromedp.Evaluate(ovSlidesJS, nil), chromedp.Evaluate(`history.length`, &entries),
		chromedp.Click(`.ov-table > summary`, chromedp.ByQuery), markPlace(`.ov-pick`, `.ov-pick`, &at))
	step("7 days", chromedp.Click(ovOption("7d"), chromedp.ByQuery), untilJS(`window.slides.length === 1 && `+ovShows("7d", "387K")), stayed(t, "7 days", `.ov-pick`, &at))
	step("30 days", chromedp.Click(ovOption("30d"), chromedp.ByQuery), untilJS(`window.slides.length === 2 && `+ovShows("30d", "397K")), stayed(t, "30 days", `.ov-pick`, &at),
		chromedp.Evaluate(`window.slides`, &slides),
		untilJS(`document.querySelector('.ov-table').open && document.querySelectorAll('.ov-table tbody tr').length === 30`))
	for _, ms := range slides {
		if ms < 150 || ms > 200 {
			t.Errorf("the highlight slid for %d ms, want 150 to 200", ms)
		}
	}

	step("the left arrow", chromedp.KeyEvent(kb.ArrowLeft), untilJS(ovShows("7d", "387K")),
		chromedp.Evaluate(`(e => e.matches('[value="7d"]') ? getComputedStyle(e.parentElement).outlineStyle : 'focus is on ' + e.outerHTML)(document.activeElement)`, &ring),
		stayed(t, "the left arrow", `.ov-pick`, &at))
	if ring != "solid" {
		t.Errorf("the option the keyboard chose has no visible focus: %q", ring)
	}
	step("Enter", chromedp.KeyEvent(kb.Enter), stayed(t, "Enter", `.ov-pick`, &at))

	hold <- true
	step("30 days, held", chromedp.Click(ovOption("30d"), chromedp.ByQuery))
	select {
	case <-held:
	case <-time.After(20 * time.Second):
		t.Fatal("30 days was never asked for")
	}
	step("1 day, while 30 is on its way", chromedp.Click(ovOption("1d"), chromedp.ByQuery), untilJS(ovShows("1d", "335K")))
	letGo()
	step("the late answer", chromedp.Sleep(500*time.Millisecond), untilJS(ovShows("1d", "335K")), stayed(t, "the late answer", `.ov-pick`, &at),
		chromedp.Evaluate(`history.length`, &after))
	if after != entries {
		t.Errorf("the switch left %d history entries, want none", after-entries)
	}

	const failShown = `document.getElementById('toast-fail').checkVisibility()`
	drop.Store(true)
	step("a dropped connection", chromedp.Click(ovOption("30d"), chromedp.ByQuery), untilJS(failShown+` && `+ovShows("1d", "335K")))
	drop.Store(false)
	step("and the next choice", chromedp.Click(ovOption("7d"), chromedp.ByQuery), untilJS(`!`+failShown+` && `+ovShows("7d", "387K")), stayed(t, "the next choice", `.ov-pick`, &at))

	step("reduced motion", emulation.SetEmulatedMedia().WithFeatures([]*emulation.MediaFeature{{Name: "prefers-reduced-motion", Value: "reduce"}}),
		untilJS(`window.slides.length > 0 && !(`+ovBusyJS+`)`), chromedp.Evaluate(`window.slides.length = 0`, nil),
		chromedp.KeyEvent(kb.ArrowRight), untilJS(ovShows("30d", "397K")), chromedp.Sleep(300*time.Millisecond), chromedp.Evaluate(`window.slides`, &slides))
	if len(slides) != 0 {
		t.Errorf("with reduced motion the highlight slid: %v ms", slides)
	}

	travel := func(how, path string) chromedp.Action {
		return chromedp.Tasks{
			chromedp.Evaluate(`window.leaving = true; navigator.locks.request('no-page-cache', () => new Promise(() => {})); void setTimeout(() => `+how+`, 50)`, nil),
			untilLoadedJS(`!window.leaving && location.pathname === '` + path + `'`),
		}
	}
	step("a reload", travel(`location.reload()`, "/"), untilJS(datastarUpJS), untilJS(ovShows("30d", "397K")))
	step("another page", chromedp.Click(ovOption("7d"), chromedp.ByQuery), untilJS(ovShows("7d", "387K")), travel(`location.assign('/cron')`, "/cron"))
	step("Back to the Overview", travel(`history.back()`, "/"), untilJS(ovShows("7d", "387K")))
	step("Back from the Overview", travel(`history.back()`, "/tools"))
}

func TestOverviewRangeFitsInChrome(t *testing.T) {
	s := harnessServer(t, Config{Addr: "127.0.0.1:0", Auth: GenerateToken()}, populated, newBlockRunner())
	ctx, _ := chromeSignedIn(t, s, 390, 844, "/")
	for _, key := range []string{"7d", "30d", "1d"} {
		var bad []string
		if err := run(ctx, chromedp.Click(ovOption(key), chromedp.ByQuery), untilJS(`document.getElementById('range-tiles').dataset.range === '`+key+`'`),
			chromedp.Evaluate(`document.querySelector('.page').style.letterSpacing = '1px'`, nil), chromedp.Evaluate(fitsJS, &bad),
			chromedp.Evaluate(`document.querySelector('.page').style.letterSpacing = ''`, nil)); err != nil {
			t.Fatalf("%s: %v", key, err)
		}
		for _, b := range bad {
			t.Errorf("%s at 390px, a pixel wider a letter: %s", key, b)
		}
	}
}

func TestOverviewRangeWithoutScriptsInChrome(t *testing.T) {
	s := overviewServer(func(context.Context, time.Time) ([]UsageRun, error) { return ovRuns(), nil }, 3, 15)
	s.cfg = Config{Addr: "127.0.0.1:0", Auth: GenerateToken()}
	ctx, srv := chromeSignedIn(t, s, 390, 844, "/")
	var loc, value string
	if err := run(ctx, emulation.SetScriptExecutionDisabled(true), chromedp.Navigate(srv.URL+"/"),
		chromedp.Click(ovOption("7d"), chromedp.ByQuery), chromedp.Click(`.ov-pick button`, chromedp.ByQuery),
		untilLoadedJS(`location.search === '?range=7d'`),
		chromedp.Location(&loc), chromedp.Text(`#range-tiles .stat-value`, &value, chromedp.ByQuery)); err != nil {
		t.Fatalf("with scripts off: %v (at %s)", err, loc)
	}
	if !strings.HasSuffix(loc, "/?range=7d") || value != "387K" {
		t.Errorf("with scripts off 7 days went to %s and shows %q tokens", loc, value)
	}
}
