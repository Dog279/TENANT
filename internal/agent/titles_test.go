package agent_test

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"tenant/internal/agent"
	"tenant/internal/memory/archive"
	"tenant/internal/memory/compress"
	"tenant/internal/memory/working"
	"tenant/internal/model"
	"tenant/internal/model/backend/vllm"
	"tenant/internal/model/testllm"
)

type titleRig struct {
	sessionRig
	dir string

	mu     sync.Mutex
	asked  []model.GenerateRequest
	reply  func(ctx context.Context) (string, error)
	finish string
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
		return &model.GenerateResponse{Text: text, FinishReason: r.finish}, nil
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
	never("switched off", operator, nil, func(c *agent.Config) { c.TitlesOn = func() bool { return false } })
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
	cutShort := "The user wants a short title. Let me think about what the conversation covers: pears"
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
		cutShort:                                         "about pears",
		"<think>\nOkay, the user talks about pears.\n</think>\nPear plan": "Pear plan",
		"<THINKING>pears</THINKING>Pear plan":                             "Pear plan",
		"Okay, pears.\n</think>\n\nPear plan":                             "Pear plan",
		"[THINK]Okay, pears.[/THINK]Pear plan":                            "Pear plan",
		"<think>" + strings.Repeat("pears ", 1000) + "</think>Pear plan":  "Pear plan",
		"<think>The user wants a title":                                   "about pears",
		"<think>The user wants a title</think>\n":                         "about pears",
	} {
		t.Run(fmt.Sprintf("%.40q", reply), func(t *testing.T) {
			r := titled(t)
			r.reply = func(context.Context) (string, error) { return reply, nil }
			if reply == cutShort {
				r.finish = "length"
			}
			r.say(t, operator, "about pears")
			if got := r.title(t); got != want || r.calls() != 1 {
				t.Errorf("title %q after %d calls, want %q", got, r.calls(), want)
			}
		})
	}
}

func TestTitle_AFailureWaitsForTenMoreMessages(t *testing.T) {
	for what, reply := range map[string]func(context.Context) (string, error){
		"an error":  func(context.Context) (string, error) { return "", model.ErrRateLimited },
		"no title":  func(context.Context) (string, error) { return "", nil },
		"a timeout": func(ctx context.Context) (string, error) { <-ctx.Done(); return "", ctx.Err() },
	} {
		t.Run(what, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				r := titled(t)
				r.reply = reply
				for i := 1; i <= 5; i++ {
					r.say(t, operator, fmt.Sprintf("question %d", i))
					time.Sleep(time.Minute)
					if got := r.title(t); got != "question 1" || r.calls() != 1 {
						t.Fatalf("after task %d: title %q after %d calls, want the first message after 1", i, got, r.calls())
					}
				}
				if _, cleared := r.ClearContext(); !cleared {
					t.Fatal("the conversation was not cleared")
				}
				r.reply = func(context.Context) (string, error) { return "Plums", nil }
				r.say(t, operator, "about plums")
				if got := r.title(t); got != "Plums" || r.calls() != 2 {
					t.Errorf("another conversation: title %q after %d calls, want its own after 2", got, r.calls())
				}
				if _, err := r.LoadSession(operator, "s"); err != nil {
					t.Fatal(err)
				}
				r.say(t, operator, "question 6")
				if got := r.title(t); got != "Plums" || r.calls() != 3 {
					t.Errorf("ten messages after the failure: title %q after %d calls, want one after 3", got, r.calls())
				}
			})
		})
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

func TestTitle_NeverBesideAnotherConversation(t *testing.T) {
	for what, leave := range map[string]func(*titleRig) error{
		"cleared": func(r *titleRig) error {
			if _, cleared := r.ClearContext(); !cleared {
				return errors.New("not cleared")
			}
			return nil
		},
		"another one opened": func(r *titleRig) error {
			_, err := r.LoadSession(operator, "old")
			return err
		},
	} {
		t.Run(what, func(t *testing.T) {
			r := titled(t)
			save(t, r.dir, "old", archive.Event{Role: "user", Content: "about figs", Origin: archive.OriginOperator})
			started, ended := make(chan struct{}, 1), make(chan error, 1)
			r.reply = func(ctx context.Context) (string, error) {
				started <- struct{}{}
				<-ctx.Done()
				ended <- ctx.Err()
				return "", ctx.Err()
			}
			r.say(t, operator, "about pears")
			<-started
			if err := leave(r); err != nil {
				t.Fatal(err)
			}
			select {
			case err := <-ended:
				if !errors.Is(err, context.Canceled) {
					t.Errorf("the title call ended with %v", err)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("the title call of the conversation that was left goes on")
			}
			r.WaitTitles()
			r.mu.Lock()
			r.reply = func(context.Context) (string, error) { return "Pears", nil }
			r.mu.Unlock()
			if _, err := r.LoadSession(operator, "s"); err != nil {
				t.Fatal(err)
			}
			r.say(t, operator, "and plums")
			if got := r.title(t); got != "Pears" || r.calls() != 2 {
				t.Errorf("back in the first conversation: title %q after %d calls, want one after 2", got, r.calls())
			}
		})
	}
}

func TestTitle_ThinkingFromARealBackendIsNoTitle(t *testing.T) {
	for name, c := range map[string]struct{ format, message, finish, want string }{
		"only thinking, cut short":   {"openai", `"content":null,"reasoning":"The user wants a short title."`, "length", "about pears"},
		"only thinking":              {"openai", `"content":"","reasoning":"The user wants a short title."`, "stop", "about pears"},
		"an answer cut short":        {"openai", `"content":"The user wants"`, "length", "about pears"},
		"thinking beside an answer":  {"openai", `"content":"Pear plan","reasoning":"The user wants a short title."`, "stop", "Pear plan"},
		"tags the format keeps":      {"openai", `"content":"<think>The user wants</think>\nPear plan"`, "stop", "Pear plan"},
		"tags the format strips":     {"glm", `"content":"<think>The user wants</think>\nPear plan"`, "stop", "Pear plan"},
		"only thinking in tags":      {"glm", `"content":"<think>The user wants a title.</think>"`, "stop", "about pears"},
		"a channel mixed into it":    {"gemma", `"content":"<|channel>thought\nThe user wants<channel|>Pear plan"`, "stop", "about pears"},
		"an empty channel before it": {"gemma", `"content":"<|channel>thought<channel|>Pear plan"`, "stop", "Pear plan"},
	} {
		t.Run(name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				fmt.Fprintf(w, `{"choices":[{"message":{"role":"assistant",%s},"finish_reason":%q}]}`, c.message, c.finish)
			}))
			defer srv.Close()
			b, err := vllm.New(t.Context(), model.Profile{ID: "x", Backend: "vllm", Endpoint: srv.URL, Model: "m", ToolFormat: c.format}, slog.New(slog.DiscardHandler))
			if err != nil {
				t.Fatal(err)
			}
			r := titled(t)
			answer := r.fake.GenerateFn
			r.fake.GenerateFn = func(ctx context.Context, req model.GenerateRequest) (*model.GenerateResponse, error) {
				if isTitleCall(req) {
					return b.(model.LLM).Generate(ctx, req)
				}
				return answer(ctx, req)
			}
			r.say(t, operator, "about pears")
			if got := r.title(t); got != c.want {
				t.Errorf("title = %q, want %q", got, c.want)
			}
		})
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
	r.ClearContext()
	r.say(t, operator, "and plums")
	check("the second model answered", 1, 1, 1)
}
