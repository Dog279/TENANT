package main

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"tenant/internal/agent"
	"tenant/internal/logs/catalog"
	"tenant/internal/logs/event"
	"tenant/internal/model"
	"tenant/internal/plugins/osys"
)

func TestSecretRefusalsAreCounted(t *testing.T) {
	s := newSecretRefusals()
	for i, c := range []struct {
		conversation, entry string
		want                int
	}{
		{"one", "/home/op/.ssh", 1},
		{"one", "/home/op/.ssh", 2},
		{"one", "/home/OP/.SSH", 3},
		{"two", "/home/op/.ssh", 1},
		{"one", "/home/op/.aws", 1},
		{"one", "/home/op/.ssh", 4},
	} {
		if got := s.attempt(c.conversation, c.entry); got != c.want {
			t.Errorf("row %d: attempt(%q, %q) = %d, want %d", i, c.conversation, c.entry, got, c.want)
		}
	}
	for i := len(s.seen); i < maxSecretRefusals; i++ {
		s.attempt("fill", fmt.Sprint(i))
	}
	if got := s.attempt("one", "/home/op/.ssh"); got != 5 || len(s.seen) != maxSecretRefusals {
		t.Errorf("a key already held in a full map: attempt %d of %d keys, want 5 of %d", got, len(s.seen), maxSecretRefusals)
	}
	if got := s.attempt("one more", "/home/op/.ssh"); got != 1 || len(s.seen) != 1 {
		t.Errorf("one key too many: attempt %d of %d keys, want 1 of 1", got, len(s.seen))
	}
}

func dispatchSecret(t *testing.T, ctx context.Context, d interface {
	Dispatch(context.Context, model.ToolCall) (string, bool, error)
}, tool string, args map[string]any) {
	t.Helper()
	b, err := json.Marshal(args)
	if err != nil {
		t.Fatal(err)
	}
	out, isErr, err := d.Dispatch(ctx, model.ToolCall{Name: tool, Arguments: b})
	if err != nil {
		t.Fatal(err)
	}
	if !isErr || !strings.HasSuffix(out, "a second one for the same file alerts the operator") || strings.Contains(out, "s3cret") {
		t.Errorf("%s: isErr=%v %q", tool, isErr, out)
	}
}

func TestSecretRefusalsAreRecordedWithTheirAttempt(t *testing.T) {
	mux, files, _, _ := secretFilesMux(t, func(context.Context, string, string) bool { return true })
	ev := captureChannelEvents(t)
	key := files[0]
	long := printFile(key) + " # " + strings.Repeat("x", 400)
	ctx := agent.WithCaller(agent.WithConversation(context.Background(), "first"), "main")
	other := withExecSurface(agent.WithConversation(ctx, "other"), surfaceDiscord)

	dispatchSecret(t, ctx, mux, "os_read_file", map[string]any{"path": key})
	dispatchSecret(t, ctx, mux, "os_exec", map[string]any{"command": long})
	dispatchSecret(t, other, mux, "os_exec", map[string]any{"command": printFile(key)})

	got := ev.matching(catalog.SecretFileRefused, "")
	want := []struct{ tool, attempt, asked, surface string }{
		{"os_read_file", "1", key, surfaceLocal},
		{"os_exec", "2", long[:300] + "…", surfaceLocal},
		{"os_exec", "1", printFile(key), surfaceDiscord},
	}
	if len(got) != len(want) {
		t.Fatalf("%d records, want %d", len(got), len(want))
	}
	for i, w := range want {
		e := got[i]
		for field, v := range map[string]string{"tool": w.tool, "attempt": w.attempt, "asked": w.asked, "agent": "main"} {
			if have := eventField(e, field).Text(); have != v {
				t.Errorf("record %d: %s = %q, want %q", i, field, have, v)
			}
		}
		if e.Actor != "agent" || e.Surface != w.surface || e.Level != event.Warning {
			t.Errorf("record %d: actor %q, surface %q, level %v", i, e.Actor, e.Surface, e.Level)
		}
		path, entry := eventField(e, "path").Text(), eventField(e, "entry").Text()
		if path == "" || path != eventField(got[0], "path").Text() || entry == "" || !strings.Contains(e.Msg, entry) {
			t.Errorf("record %d: path %q, entry %q, message %q", i, path, entry, e.Msg)
		}
		if strings.Contains(e.Msg, "xxx") {
			t.Errorf("record %d: the message holds the command: %q", i, e.Msg)
		}
	}
}

func TestOneShotSecretRefusalsAreRecorded(t *testing.T) {
	_, files, c, _ := secretFilesMux(t, nil)
	ev := captureChannelEvents(t)
	d := osys.NewDispatcher(nil, oneShotOSPolicy(c.cfgDir, c.dataDir, "", c.lc, true, false))
	dispatchSecret(t, context.Background(), d, "os_exec", map[string]any{"command": printFile(files[0])})
	if n := len(ev.matching(catalog.SecretFileRefused, "")); n != 1 {
		t.Errorf("%d records, want 1", n)
	}
}
