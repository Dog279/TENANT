package dashboard

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/chromedp"

	"tenant/internal/memory/working"
)

const cardGapsJS = `(() => {
  const card = '.card, .tgroup, .q-item, .fact, .resolve-card, .banner, .busy, .empty, .msg, .toolrun, .lg-grid, .lg-detail', out = [];
  const seen = e => (r => r.width > 0 && r.height > 0)(e.getBoundingClientRect()) && e.checkVisibility() && !['absolute', 'fixed'].includes(getComputedStyle(e).position);
  const kids = e => [...e.children].flatMap(k => getComputedStyle(k).display === 'contents' ? kids(k) : seen(k) ? [k] : []);
  const holds = e => !e.matches(card) && [...e.querySelectorAll(card)].some(seen);
  const scrolls = e => /auto|scroll/.test(getComputedStyle(e).overflowY);
  const call = e => (e.id ? '#' + e.id : e.className ? '.' + e.className.trim().replace(/\s+/g, '.') : e.tagName.toLowerCase()) + ' "' + (e.matches('.cards') ? 'a row of tiles' : (e.querySelector('.card-head, .stat-label, .nm') || e).textContent.trim().replace(/\s+/g, ' ').slice(0, 28)) + '"';
  const box = e => (r => ({top: r.top, bottom: r.bottom, left: r.left, right: r.right, first: call(e), last: call(e), card: e.matches(card)}))(e.getBoundingClientRect());
  const join = l => ({top: Math.min(...l.map(b => b.top)), bottom: Math.max(...l.map(b => b.bottom)), left: Math.min(...l.map(b => b.left)), right: Math.max(...l.map(b => b.right)), first: l[0].first, last: l.at(-1).last, card: l.some(b => b.card)});
  const rows = e => {
    const lines = [];
    for (const k of kids(e).sort((a, b) => a.getBoundingClientRect().top - b.getBoundingClientRect().top)) {
      const r = k.getBoundingClientRect(), line = lines.at(-1);
      if (line && r.top < line.bottom - 1) { line.items.push(k); line.bottom = Math.max(line.bottom, r.bottom); } else lines.push({items: [k], bottom: r.bottom});
    }
    return lines.flatMap(({items}) => {
      if (items.length === 1 && holds(items[0]) && !scrolls(items[0])) return rows(items[0]);
      const cells = items.map(k => holds(k) ? column(k) : box(k)).sort((a, b) => a.left - b.left);
      cells.slice(1).forEach((b, i) => b.card && cells[i].card && b.left > cells[i].right - 1 && out.push({way: 'across', column: call(e), a: cells[i].first, b: b.first, px: b.left - cells[i].right}));
      return [join(cells)];
    });
  };
  const column = e => {
    const l = rows(e), r = e.getBoundingClientRect();
    l.slice(1).forEach((b, i) => out.push({way: 'down', column: e.id ? '#' + e.id : '.' + e.className.trim().replace(/\s+/g, '.'), a: l[i].last, b: b.first, px: b.top - l[i].bottom}));
    const all = join(l), pad = getComputedStyle(e);
    return scrolls(e) ? {...all, top: e.scrollHeight > e.clientHeight ? r.top + parseFloat(pad.paddingTop) : all.top, bottom: r.bottom - parseFloat(pad.paddingBottom)} : all;
  };
  column(document.querySelector('.page'));
  return out;
})()`

type cardGap struct {
	Way, Column, A, B string
	Px                float64
}

func TestCardGapsInChrome(t *testing.T) {
	const want = 16
	said := []working.Message{
		{Role: "user", Content: "one"}, {Role: "assistant", Content: "two"},
		{Role: "user", Content: "three"}, {Role: "assistant", Content: "four"},
	}
	for _, mode := range []fakeMode{populated, failing} {
		for _, size := range [][2]int{{1280, 900}, {390, 844}} {
			t.Run(fmt.Sprintf("%s at %dpx", []string{"populated", "failing"}[mode], size[0]), func(t *testing.T) {
				s := harnessServer(t, Config{Addr: "127.0.0.1:0", Auth: GenerateToken()}, mode, newBlockRunner())
				s.SetTranscript(func() []working.Message { return said })
				ctx, srv := chromeSignedIn(t, s, size[0], size[1], "/safety")
				down := 0
				for _, p := range append([]string{"/logs?q=", "/logs/components"}, harnessPages...) {
					var gaps []cardGap
					var bad []string
					ready := `document.fonts.status === 'loaded'`
					if strings.HasPrefix(p, "/chat") {
						ready = `document.querySelector('.chat-q .q-item')?.checkVisibility()`
					}
					if err := run(ctx, chromedp.Navigate(srv.URL+p), chromedp.WaitReady(".page", chromedp.ByQuery),
						chromedp.Poll(ready, nil, chromedp.WithPollingTimeout(10*time.Second)),
						chromedp.Evaluate(cardGapsJS, &gaps), chromedp.Evaluate(fitsJS, &bad)); err != nil {
						t.Fatalf("%s: %v", p, err)
					}
					for _, g := range gaps {
						line := fmt.Sprintf("%s | %s | %s | %s | %s | %s", p, g.Way, g.Column, g.A, g.B, strconv.FormatFloat(g.Px, 'f', 1, 64))
						if g.Way == "down" {
							down++
						}
						if math.Abs(g.Px-want) > 0.5 {
							t.Errorf("%s, want %d", line, want)
						} else if testing.Verbose() {
							t.Log(line)
						}
					}
					for _, b := range bad {
						t.Errorf("%s: %s", p, b)
					}
				}
				if down < 40 {
					t.Errorf("measured %d gaps down the pages, want 40 or more", down)
				}
			})
		}
	}
}
