package cmdreg

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"testing"
	"time"
)

func TestChatCommands_AreARegistry(t *testing.T) {
	r := ChatRegistry()
	if n := len(r.Commands()); n != 8 {
		t.Fatalf("%d commands, want 8", n)
	}
	name := regexp.MustCompile(`^/[a-z?]{1,16}$`)
	for _, c := range r.Commands() {
		if c.Run.Do == nil {
			t.Errorf("%s has no Do", c.Names[0])
		}
		if c.Run.Slow != (c.Run.Start != "") {
			t.Errorf("%s: slow = %v, start = %q", c.Names[0], c.Run.Slow, c.Run.Start)
		}
		for _, n := range c.Names {
			if !name.MatchString(n) {
				t.Errorf("name %q", n)
			}
		}
	}
	for alias, first := range map[string]string{
		"/new": "/clear", "/compact": "/compress", "/who": "/whoami", "/img": "/image", "/?": "/help",
	} {
		if c := r.Lookup(alias); c == nil || c.Names[0] != first {
			t.Errorf("%s does not resolve to %s", alias, first)
		}
	}
}

func compactHost(before, after int, changed, busy bool, err error) *ChatHost {
	return &ChatHost{Compact: func(context.Context) (int, int, bool, bool, error) { return before, after, changed, busy, err }}
}

func expandHost(text string, err error) *ChatHost {
	return &ChatHost{Expand: func(context.Context) (string, error) { return text, err }}
}

func TestChatHandlers(t *testing.T) {
	boom := errors.New("boom")
	late := context.DeadlineExceeded
	mark := func(s string, err error) func() (string, error) {
		return func() (string, error) { return s, err }
	}
	cases := []struct {
		what, name, arg string
		host            *ChatHost
		said            string
		ran             bool
	}{
		{"no clear", "/clear", "", &ChatHost{}, "starting a new conversation is not available here", false},
		{"clear", "/new", "", &ChatHost{Clear: func() (string, bool) { return "cleared", true }}, "cleared", true},
		{"clear refused", "/clear", "", &ChatHost{Clear: func() (string, bool) { return "running", false }}, "running", false},
		{"no compact", "/compact", "", &ChatHost{}, "compacting is not available here", false},
		{"compact busy", "/compact", "", compactHost(0, 0, false, true, nil), "not compacted: a task is still running. Try again when it's done.", false},
		{"compact fails", "/compact", "", compactHost(9, 9, false, false, boom), "not compacted: boom", true},
		{"compact too late", "/compact", "", compactHost(9, 9, false, false, late), "not compacted: context deadline exceeded", true},
		{"compact short", "/compact", "", compactHost(3, 3, false, false, nil), "nothing to compact yet (the conversation is still short)", true},
		{"compact shortens", "/compact", "", compactHost(9, 9, true, false, nil), "shortened old tool results (nothing to summarize yet)", true},
		{"compact", "/compress", "", compactHost(40, 7, true, false, nil), "compacted the conversation: 40 → 7 messages", true},
		{"no expand", "/expand", "", &ChatHost{}, "showing what a summary replaced is not available here", false},
		{"expand fails", "/expand", "", expandHost("", boom), "could not read it: boom", true},
		{"expand too late", "/expand", "", expandHost("", late), "could not read it: context deadline exceeded", true},
		{"expand empty", "/expand", "", expandHost("", nil), "nothing has been compacted yet", true},
		{"expand", "/expand", "", expandHost("old", nil), "old", true},
		{"no whoami", "/whoami", "", &ChatHost{}, "who is running is not available here", false},
		{"whoami", "/who", "", &ChatHost{Whoami: func() (string, string, string) { return "a", "b", "c" }}, "agent:    a\nbackend:  b\nmodel:    c", true},
		{"no ack", "/ack", "", &ChatHost{Undo: mark("bad", nil)}, "feedback isn't available here", false},
		{"ack fails", "/ack", "", &ChatHost{Ack: mark("", boom)}, "not marked: boom", true},
		{"ack", "/ack", "", &ChatHost{Ack: mark("good", nil), Undo: mark("bad", nil)}, "good", true},
		{"no undo", "/undo", "", &ChatHost{Ack: mark("good", nil)}, "feedback isn't available here", false},
		{"undo fails", "/undo", "", &ChatHost{Undo: mark("", boom)}, "not marked: boom", true},
		{"undo", "/undo", "", &ChatHost{Ack: mark("good", nil), Undo: mark("bad", nil)}, "bad", true},
		{"no image", "/image", "x.png", &ChatHost{}, "images can't be attached here", false},
		{"image", "/img", "x.png", &ChatHost{Image: func(_ context.Context, arg string) (string, bool) { return "got " + arg, true }}, "got x.png", true},
		{"image refused", "/image", "x.png", &ChatHost{Image: func(_ context.Context, arg string) (string, bool) { return "no " + arg, false }}, "no x.png", false},
		{"host help", "/help", "agents", &ChatHost{Help: func(topic string) string { return "about " + topic }}, "about agents", true},
		{"help", "/?", "", &ChatHost{}, ChatHelp(), true},
	}
	r := ChatRegistry()
	for _, c := range cases {
		said, ran := r.Lookup(c.name).Run.Do(context.Background(), c.host, c.arg)
		if said != c.said || ran != c.ran {
			t.Errorf("%s: %q, %v; want %q, %v", c.what, said, ran, c.said, c.ran)
		}
	}
}

func TestChatHandlers_CheckCompact(t *testing.T) {
	check := ChatRegistry().Lookup("/compact").Run.Check
	idle := compactHost(1, 1, false, false, nil)
	free := compactHost(1, 1, false, false, nil)
	free.Busy = func() bool { return false }
	busy := compactHost(1, 1, false, false, nil)
	busy.Busy = func() bool { return true }
	for _, c := range []struct {
		what string
		host *ChatHost
		want string
	}{
		{"no compact", &ChatHost{Busy: func() bool { return true }}, "compacting is not available here"},
		{"busy", busy, "not compacted: a task is still running. Try again when it's done."},
		{"not busy", free, ""},
		{"no busy function", idle, ""},
	} {
		if got := check(c.host); got != c.want {
			t.Errorf("%s: %q, want %q", c.what, got, c.want)
		}
	}
}

func TestChatHandlers_SlowOnesEndWithTheirContext(t *testing.T) {
	for _, name := range []string{"/compact", "/expand"} {
		ctx, cancel := context.WithCancel(context.Background())
		wait := func(cctx context.Context) error {
			until, ok := cctx.Deadline()
			if left := time.Until(until); !ok || left > ChatSlowTimeout || left < ChatSlowTimeout-time.Minute {
				t.Errorf("%s: deadline in %v (%v), want %v", name, left, ok, ChatSlowTimeout)
			}
			cancel()
			select {
			case <-cctx.Done():
				return cctx.Err()
			case <-time.After(10 * time.Second):
				return errors.New("the context was not cancelled")
			}
		}
		h := &ChatHost{
			Compact: func(cctx context.Context) (int, int, bool, bool, error) { return 5, 5, false, false, wait(cctx) },
			Expand:  func(cctx context.Context) (string, error) { return "", wait(cctx) },
		}
		said, ran := ChatRegistry().Lookup(name).Run.Do(ctx, h, "")
		if said != "stopped: nothing was changed" || !ran {
			t.Errorf("%s: %q, %v", name, said, ran)
		}
	}
}

func TestChatHelp(t *testing.T) {
	lines := strings.Split(ChatHelp(), "\n")
	cmds := ChatCommands()
	if lines[0] != "Commands in this chat:" || len(lines) != len(cmds)+1 {
		t.Fatalf("help = %q", lines)
	}
	for i, c := range cmds {
		if want := "  " + strings.Join(c.Names, ", ") + "  "; !strings.HasPrefix(lines[i+1], want) || !strings.HasSuffix(lines[i+1], c.Summary) {
			t.Errorf("line %d = %q, want %q and its summary", i+1, lines[i+1], want)
		}
	}
}
