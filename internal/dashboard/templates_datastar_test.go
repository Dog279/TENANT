package dashboard

import (
	"io/fs"
	"regexp"
	"strings"
	"testing"
)

func TestTemplates_NoDeadHyphenDatastarAttrs(t *testing.T) {
	dead := regexp.MustCompile(`data-(on|bind|text|show|class|attr|computed)-[a-z]+`)
	live := map[string]bool{"data-on-intersect": true, "data-on-interval": true, "data-on-signal": true}
	walked := 0
	err := fs.WalkDir(ssrFS, ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".html") {
			return err
		}
		walked++
		b, rerr := ssrFS.ReadFile(path)
		if rerr != nil {
			return rerr
		}
		for _, m := range dead.FindAllString(string(b), -1) {
			if live[m] {
				continue
			}
			t.Errorf("%s uses dead hyphen-form Datastar attr %q — Datastar v1.0.1 silently ignores it; use the colon form (e.g. data-on:click)", path, m)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if walked == 0 {
		t.Fatal("no templates scanned — embed FS path wrong?")
	}
}

const liveOpener = `data-signals:_live="true" data-on:datastar-fetch="evt.detail.el === el && ($_live = !['error', 'retrying', 'retries-failed', 'finished'].includes(evt.detail.type))"`

func TestTemplates_SSEReconnectsIndefinitely(t *testing.T) {
	openers := map[string]string{
		"templates/chat.html":     "@get('/events'",
		"templates/logs.html":     "@get('{{.TailURL}}'",
		"templates/safety.html":   "@get('/events?only=approvals'",
		"templates/research.html": "@get('/research/live'",
	}
	for name, ep := range openers {
		b, err := ssrFS.ReadFile(name)
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		body := string(b)
		if !strings.Contains(body, ep) {
			t.Errorf("%s no longer opens its SSE (%s)", name, ep)
		}
		if !strings.Contains(body, "retryMaxCount:1000000") {
			t.Errorf("%s opens an SSE without an unbounded reconnect cap — a dropped SSE (e.g. after a server restart) will stop updating permanently:\n%s", name, body)
		}
	}
	for _, name := range []string{"templates/research.html"} {
		b, _ := ssrFS.ReadFile(name)
		if !strings.Contains(string(b), "openWhenHidden:true") {
			t.Errorf("%s must set openWhenHidden:true so it keeps updating in a backgrounded tab", name)
		}
	}
	for _, name := range []string{"templates/safety.html", "templates/research.html"} {
		b, _ := ssrFS.ReadFile(name)
		for _, want := range []string{liveOpener, `<p class="banner warn live-off" style="display:none" data-show="$_live === false">`} {
			if !strings.Contains(string(b), want) || strings.Contains(string(b), "data-indicator:_live") {
				t.Errorf("%s: the opener needs %s, and no data-indicator:_live", name, want)
			}
		}
	}
}
