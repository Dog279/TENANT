package agent_test

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"tenant/internal/agent"
	"tenant/internal/memory/archive"
	"tenant/internal/memory/compress"
	"tenant/internal/memory/working"
	"tenant/internal/model"
	"tenant/internal/model/testllm"
)

type titleRig struct {
	sessionRig
	dir string

	mu     sync.Mutex
	asked  []model.GenerateRequest
	reply  func(ctx context.Context) (string, error)
	answer func(ctx context.Context) error
}

func isTitleCall(req model.GenerateRequest) bool {
	return len(req.Messages) == 2 && strings.HasPrefix(req.Messages[0].Content, "You name conversations.")
}

func titled(t *testing.T, mutate ...func(*agent.Config)) *titleRig {
	t.Helper()
	r := &titleRig{dir: t.TempDir(), reply: func(context.Context) (string, error) { return "Pear harvest plan", nil }}
	on := func(c *agent.Config) { c.TitlesUntil, c.Origin = t.Context(), archive.OriginOperator }
	r.sessionRig = rig(t, r.dir, "s", nil, dispatchOK("unused"), append([]func(*agent.Config){on}, mutate...)...)
	r.fake.GenerateFn = func(ctx context.Context, req model.GenerateRequest) (*model.GenerateResponse, error) {
		if !isTitleCall(req) {
			if r.answer != nil {
				if err := r.answer(ctx); err != nil {
					return nil, err
				}
			}
			return &model.GenerateResponse{Text: "done", FinishReason: "stop"}, nil
		}
		r.mu.Lock()
		r.asked = append(r.asked, req)
		reply := r.reply
		r.mu.Unlock()
		text, err := reply(ctx)
		if err != nil {
			return nil, err
		}
		return &model.GenerateResponse{Text: text}, nil
	}
	t.Cleanup(r.WaitTitles)
	return r
}

func (r *titleRig) calls() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.asked)
}

func (r *titleRig) say(t *testing.T, ctx context.Context, query string) {
	t.Helper()
	res, err := r.Turn(ctx, agent.TurnRequest{UserQuery: query})
	if err != nil || res.Response != "done" {
		t.Fatalf("%q was answered %+v, %v", query, res, err)
	}
}

func (r *titleRig) title(t *testing.T) string {
	t.Helper()
	r.WaitTitles()
	info, err := archive.NewSessionIndex(archive.NewWriter(r.dir), "test-agent").Session(r.SessionID())
	if err != nil {
		t.Fatal(err)
	}
	return info.Title
}

func TestTitle_AfterTheFirstAnswerAndTenMoreMessages(t *testing.T) {
	r := titled(t)
	for i := 1; i <= 11; i++ {
		r.mu.Lock()
		r.reply = func(context.Context) (string, error) { return fmt.Sprintf("Title after task %d", i), nil }
		r.mu.Unlock()
		r.say(t, operator, fmt.Sprintf("question %d", i))
		want, calls := "Title after task 1", 1
		if i >= 6 {
			want, calls = "Title after task 6", 2
		}
		if i == 11 {
			want, calls = "Title after task 11", 3
		}
		if got := r.title(t); got != want || r.calls() != calls {
			t.Errorf("after task %d: title %q after %d calls, want %q after %d", i, got, r.calls(), want, calls)
		}
	}
	for _, m := range r.w.Messages() {
		if strings.Contains(m.Content, "Title after") {
			t.Errorf("a title went into the conversation: %+v", m)
		}
	}
}

func TestTitle_NotAsked(t *testing.T) {
	stopped, stop := context.WithCancel(operator)
	stop()
	never := func(name string, ctx context.Context, setup func(*titleRig), mutate ...func(*agent.Config)) {
		t.Run(name, func(t *testing.T) {
			r := titled(t, mutate...)
			if setup != nil {
				setup(r)
			}
			_, _ = r.Turn(ctx, agent.TurnRequest{UserQuery: "about pears"})
			r.WaitTitles()
			if n := r.calls(); n != 0 {
				t.Errorf("the model was asked for a title %d times", n)
			}
		})
	}
	never("not wired", operator, nil, func(c *agent.Config) { c.TitlesUntil = nil })
	never("not the operator's task", context.Background(), nil)
	never("a relay's agent", operator, nil, func(c *agent.Config) { c.Origin = archive.OriginRelay })
	never("no archive", operator, nil, func(c *agent.Config) { c.Archive = nil })
	never("the echo stand-in", operator, func(r *titleRig) {
		p, err := r.Router().ForRole(model.RolePlanner)
		if err != nil {
			t.Fatal(err)
		}
		p.Backend = "echo"
		r.Router().RegisterBackend("echo", func(context.Context, model.Profile, *slog.Logger) (any, error) { return r.fake, nil })
		if err := r.Router().SetProfiles([]model.Profile{p}); err != nil {
			t.Fatal(err)
		}
	})
	never("the task was stopped", stopped, nil)
	never("the task failed", operator, func(r *titleRig) { r.answer = func(context.Context) error { return errors.New("no model") } })
	never("Tenant is stopping", operator, nil, func(c *agent.Config) { c.TitlesUntil = stopped })
	never("renamed", operator, func(r *titleRig) {
		save(t, r.dir, "s", archive.Event{Role: "user", Content: "earlier", Origin: archive.OriginOperator})
		if err := archive.NewSessionIndex(archive.NewWriter(r.dir), "test-agent").Rename("s", "Mine"); err != nil {
			t.Fatal(err)
		}
	})
}

func TestTitle_ReplyIsCleaned(t *testing.T) {
	for reply, want := range map[string]string{
		"\n  \"Pear harvest plan\"  \nBecause you asked": "Pear harvest plan",
		"## **Pear** `harvest` plan":                     "Pear harvest plan",
		"“Pear harvest”":                                 "Pear harvest",
		"- *Pear*\tharvest":                              "Pear harvest",
		"Port the parser to C#":                          "Port the parser to C#",
		"Pear\x1b[31m\u202e harvest\x00":                 "Pear[31m harvest",
		"Pear harvest\u2028ignored":                      "Pear harvest",
		strings.Repeat("é", 500):                         strings.Repeat("é", 79) + "…",
		strings.Repeat("é", 80):                          strings.Repeat("é", 80),
		"":                                               "about pears",
		" \n\"\"\n":                                      "about pears",
		"<tool_call>{}</tool_call>":                      "about pears",
		"Title: Fleet setup notes":                       "Fleet setup notes",
		"title - Fleet setup notes":                      "Fleet setup notes",
		"TITLE – Fleet setup notes":                      "Fleet setup notes",
		"**Title:** Fleet setup notes":                   "Fleet setup notes",
		"Title: \"Fleet setup notes\"":                   "Fleet setup notes",
		"Conversation title: Fleet setup notes":          "Fleet setup notes",
		"Conversation title - Fleet setup notes":         "Fleet setup notes",
		"Title: Title: a history":                        "Title: a history",
		"Titles of nobility in Spain":                    "Titles of nobility in Spain",
		"Fleet setup: title and tags":                    "Fleet setup: title and tags",
		"Title:":                                         "about pears",
		"Title - ":                                       "about pears",
	} {
		t.Run(fmt.Sprintf("%.40q", reply), func(t *testing.T) {
			r := titled(t)
			r.reply = func(context.Context) (string, error) { return reply, nil }
			r.say(t, operator, "about pears")
			if got := r.title(t); got != want || r.calls() != 1 {
				t.Errorf("title %q after %d calls, want %q", got, r.calls(), want)
			}
		})
	}
}

func TestTitle_FailureLeavesTheConversationUsable(t *testing.T) {
	r := titled(t)
	r.reply = func(context.Context) (string, error) { return "", model.ErrRateLimited }
	r.say(t, operator, "about pears")
	if got := r.title(t); got != "about pears" {
		t.Errorf("title = %q", got)
	}
	r.reply = func(context.Context) (string, error) { return "Pears", nil }
	r.say(t, operator, "and plums")
	if got := r.title(t); got != "Pears" || r.calls() != 2 {
		t.Errorf("title %q after %d calls", got, r.calls())
	}
}

func TestTitle_NeverBesideATask(t *testing.T) {
	r := titled(t)
	started, cancelled := make(chan struct{}, 1), make(chan struct{}, 1)
	r.reply = func(ctx context.Context) (string, error) {
		until, ok := ctx.Deadline()
		if left := time.Until(until); !ok || left > 30*time.Second || left < 20*time.Second {
			t.Errorf("a title may take %s, want about 30s", left)
		}
		started <- struct{}{}
		<-ctx.Done()
		cancelled <- struct{}{}
		return "", ctx.Err()
	}
	r.say(t, operator, "about pears")
	<-started
	r.answer = func(context.Context) error {
		select {
		case <-cancelled:
		case <-time.After(5 * time.Second):
			t.Error("the title call goes on while the next task runs")
		}
		r.WaitTitles()
		return nil
	}
	r.mu.Lock()
	r.reply = func(context.Context) (string, error) { return "Pears", nil }
	r.mu.Unlock()
	r.say(t, operator, "and plums")
	if got := r.title(t); got != "Pears" || r.calls() != 2 {
		t.Errorf("title %q after %d calls", got, r.calls())
	}
}

func TestTitle_OneCallAtATime(t *testing.T) {
	r := titled(t)
	started, release := make(chan struct{}, 9), make(chan struct{})
	r.reply = func(context.Context) (string, error) {
		started <- struct{}{}
		<-release
		return "Pears", nil
	}
	r.say(t, operator, "about pears")
	<-started
	r.say(t, operator, "and plums")
	r.say(t, operator, "and figs")
	if n := r.calls(); n != 1 {
		t.Errorf("%d title calls at once", n)
	}
	close(release)
	if got := r.title(t); got != "about pears" {
		t.Errorf("a call that was cancelled wrote %q", got)
	}
}

func TestTitle_StopsWithTenant(t *testing.T) {
	life, stop := context.WithCancel(context.Background())
	r := titled(t, func(c *agent.Config) { c.TitlesUntil = life })
	started := make(chan struct{})
	r.reply = func(ctx context.Context) (string, error) {
		close(started)
		<-ctx.Done()
		return "too late", nil
	}
	r.say(t, operator, "about pears")
	<-started
	stop()
	if got := r.title(t); got != "about pears" {
		t.Errorf("title = %q", got)
	}
}

func TestTitle_ExcerptIsBounded(t *testing.T) {
	long := strings.Repeat("é", 5000)
	r := titled(t)
	r.w.Replace([]working.Message{
		{Role: "user", Content: "FIRST " + long}, {Role: "assistant", Content: "SECOND " + long},
		{Role: "tool", Content: "SECRET RESULT", ToolCallID: "c"}, {Role: "user", Content: "[A check of your answer] NUDGE"},
		{Role: "user", Content: "THIRD " + long}, {Role: "assistant", Content: "FOURTH " + long}, {Role: "user", Content: "FIFTH " + long},
	})
	r.say(t, operator, "SIXTH "+long)
	r.title(t)
	sent := r.asked[0].Messages[1].Content
	if len(sent) > 4<<10 || len(r.asked[0].Tools) != 0 {
		t.Errorf("%d bytes and %d tools", len(sent), len(r.asked[0].Tools))
	}
	for word, want := range map[string]bool{"FIRST": true, "SECOND": false, "THIRD": true, "SIXTH": true, "done": true, "SECRET": false, "NUDGE": false} {
		if strings.Contains(sent, word) != want {
			t.Errorf("%s in the excerpt: %v, want %v\n%.300s", word, !want, want, sent)
		}
	}

	r = titled(t)
	r.w.Replace([]working.Message{{Role: "user", Content: compress.SummaryPrefix + "\n\nthe pear summary", Kind: compress.KindCompactionSummary}})
	r.say(t, operator, "go on")
	r.title(t)
	if sent := r.asked[0].Messages[1].Content; !strings.HasPrefix(sent, "Summary of the earlier part:\nthe pear summary\n") || !strings.Contains(sent, "user: go on") {
		t.Errorf("the excerpt of a compacted conversation is %q", sent)
	}
}

func TestTitle_AsksOnlyTheModelThatAnswered(t *testing.T) {
	r := titled(t, func(c *agent.Config) {
		c.Stream = true
		p, err := c.Router.ForRole(model.RolePlanner)
		if err != nil {
			t.Fatal(err)
		}
		p.ID, p.Backend = "second", "other"
		if err := c.Router.AddFallbackProfiles(p); err != nil {
			t.Fatal(err)
		}
		c.Router.SetFallbackChain(model.RolePlanner, []string{"second"})
	})
	second, fellBack := testllm.New(), 0
	r.Router().SetFailoverObserver(func(model.FailoverEvent) { fellBack++ })
	r.Router().RegisterBackend("other", func(context.Context, model.Profile, *slog.Logger) (any, error) { return second, nil })
	answers := func(context.Context, model.GenerateRequest) (<-chan model.StreamChunk, error) {
		ch := make(chan model.StreamChunk, 1)
		ch <- model.StreamChunk{Delta: "done", FinishReason: "stop"}
		close(ch)
		return ch, nil
	}
	refuses := func(context.Context, model.GenerateRequest) (*model.GenerateResponse, error) {
		return nil, model.ErrRateLimited
	}
	r.fake.GenerateFn, second.GenerateFn = refuses, refuses
	check := func(when string, first, other, moved int) {
		t.Helper()
		r.WaitTitles()
		if len(r.fake.Generated) != first || len(second.Generated) != other || fellBack != moved {
			t.Errorf("%s: the first model was asked for %d titles, the second for %d, with %d fallbacks; want %d, %d, %d",
				when, len(r.fake.Generated), len(second.Generated), fellBack, first, other, moved)
		}
	}
	r.fake.GenerateStreamFn, second.GenerateStreamFn = answers, answers
	r.say(t, operator, "about pears")
	check("the first model answered", 1, 0, 0)
	r.fake.GenerateStreamFn = func(context.Context, model.GenerateRequest) (<-chan model.StreamChunk, error) {
		return nil, model.ErrRateLimited
	}
	r.say(t, operator, "and plums")
	check("the second model answered", 1, 1, 1)
}
