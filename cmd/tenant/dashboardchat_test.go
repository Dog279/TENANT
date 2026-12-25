package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/png"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"tenant/internal/agent"
	"tenant/internal/attach"
	"tenant/internal/dashboard"
	"tenant/internal/memory/episodic"
	"tenant/internal/memory/working"
	"tenant/internal/model"
)

func TestDashChatWhoami(t *testing.T) {
	dir := t.TempDir()
	mc := &modelControl{cfgDir: dir}
	ask := func(c *commonFlags, want [3]string) {
		t.Helper()
		id, backend, name := whoami(c, mc)()
		if got := [3]string{id, backend, name}; got != want {
			t.Errorf("whoami = %q, want %q", got, want)
		}
	}
	ask(&commonFlags{agent: "main", backend: "echo", vllmModel: "ignored"}, [3]string{"main", "echo", "echo"})
	ask(&commonFlags{agent: "main", backend: "vllm"}, [3]string{"main", "vllm", "vllm"})
	c := &commonFlags{agent: "main", backend: "vllm", vllmModel: "launch-model"}
	ask(c, [3]string{"main", "vllm", "launch-model"})

	lc := &launchConfig{Provider: "one", Providers: map[string]*providerConfig{
		"one": {Kind: "vllm", Model: "first-model"}, "two": {Kind: "vllm", Model: "second-model"},
	}}
	for name, want := range map[string]string{"one": "first-model", "two": "second-model"} {
		lc.Provider = name
		if err := lc.Save(dir); err != nil {
			t.Fatal(err)
		}
		ask(c, [3]string{"main", "vllm", want})
	}
}

type idleCompactor struct{}

func (idleCompactor) Compact(_ context.Context, msgs []working.Message) ([]working.Message, bool, error) {
	return msgs, false, nil
}

func TestDashChat_WiresEachCommand(t *testing.T) {
	ctx := context.Background()
	es, err := episodic.Open(filepath.Join(t.TempDir(), "e.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer es.Close()
	c := &commonFlags{backend: "echo", agent: "main", cfgDir: t.TempDir(), dataDir: t.TempDir()}
	mc := &modelControl{cfgDir: c.cfgDir, dataDir: c.dataDir, agentID: c.agent}
	echo := newEchoAgentForAdd(t)
	chat := dashChat(c, &pluginFlags{}, echo, mc, es)
	for _, press := range []func() (string, error){chat.Commands.Ack, chat.Commands.Undo} {
		var plain dashboard.PlainError
		if said, err := press(); said != "" || !errors.As(err, &plain) || plain != "there is no answer to mark yet" {
			t.Errorf("with nothing to mark: %q, %v", said, err)
		}
	}
	var ids []int64
	for _, session := range []string{echo.SessionID(), "sess_left"} {
		id, err := es.Insert(ctx, &episodic.Episode{AgentID: "main", SessionID: session, Prompt: "p", Response: "r", EmbedderID: "x", Embedding: []float32{1, 0}})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}

	for _, mark := range []struct {
		press func() (string, error)
		want  string
	}{{chat.Commands.Ack, episodic.FeedbackAck}, {chat.Commands.Undo, episodic.FeedbackUndo}} {
		if _, err := mark.press(); err != nil {
			t.Fatal(err)
		}
		if eps, err := es.Recent(ctx, "main", 2); err != nil || len(eps) != 2 || eps[0].ID != ids[0] || eps[0].UserFeedback != mark.want || eps[1].UserFeedback != "" {
			t.Errorf("the episodes are %+v (%v), want feedback %q on the open conversation's answer alone", eps, err, mark.want)
		}
	}
	if _, cleared := echo.ClearContext(); !cleared {
		t.Fatal("the conversation was not cleared")
	}
	if said, err := chat.Commands.Undo(); said != "" || err == nil || err.Error() != "there is no answer to mark yet" {
		t.Errorf("in a new conversation: %q, %v", said, err)
	}
	if chat.Commands.Compact != nil {
		t.Error("Compact is offered without a compactor")
	}
	if text, err := chat.Commands.Expand(ctx); text != "" || err != nil {
		t.Errorf("Expand on a fresh agent: %q, %v", text, err)
	}
	if id, backend, _ := chat.Commands.Whoami(); id != "main" || backend != "echo" {
		t.Errorf("Whoami: %q %q", id, backend)
	}
	if chat.Context == nil || chat.Context() != (agent.ContextReport{}) {
		t.Error("Context is not the agent's, or is not empty before any request")
	}

	r, err := buildRouter(c, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	ag, err := agent.New(agent.Config{AgentID: "main", Router: r, Working: working.New(), Tools: agent.NewStaticRegistry(), Compactor: idleCompactor{},
		Attachments: attach.NewStore(t.TempDir()),
		Dispatcher:  agent.DispatcherFunc(func(context.Context, model.ToolCall) (string, bool, error) { return "", false, nil })})
	if err != nil {
		t.Fatal(err)
	}
	chat = dashChat(c, &pluginFlags{}, ag, mc, es)
	compact := chat.Commands.Compact
	if compact == nil {
		t.Fatal("Compact is not offered with a compactor")
	}
	if before, after, changed, busy, err := compact(ctx); before != 0 || after != 0 || changed || busy || err != nil {
		t.Errorf("Compact on a fresh agent: %d, %d, %v, %v", before, after, busy, err)
	}
	if chat.Commands.Image == nil || chat.Next == nil || chat.Held == nil || chat.Drop == nil {
		t.Fatal("Image, Next, Held or Drop is not wired")
	}
	if said, ran := chat.Commands.Image(ctx, pngFile(t, t.TempDir(), "shot.png")); !ran {
		t.Errorf("Image: %q", said)
	}
	if req := chat.Next(agent.TurnRequest{}); len(req.Images) != 1 || req.Images[0].Name != "shot.png" {
		t.Errorf("the next task carries %+v, want the one image", req.Images)
	}
	if req := chat.Next(agent.TurnRequest{}); len(req.Images) != 0 {
		t.Errorf("the task after it carries %+v, want none", req.Images)
	}
	if said, ran := chat.Commands.Image(ctx, pngFile(t, t.TempDir(), "wrong.png")); !ran || chat.Held() != 1 {
		t.Errorf("Image: %q, %d held, want 1", said, chat.Held())
	}
	chat.Drop()
	if req := chat.Next(agent.TurnRequest{}); chat.Held() != 0 || len(req.Images) != 0 {
		t.Errorf("a dropped image is still held: %+v", req.Images)
	}
}

func pngFile(t *testing.T, dir, name string) string {
	t.Helper()
	var pic bytes.Buffer
	if err := png.Encode(&pic, image.NewRGBA(image.Rect(0, 0, 12, 9))); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, pic.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestDashChatImage(t *testing.T) {
	fakeHome(t)
	ctx, dir := context.Background(), t.TempDir()
	c := &commonFlags{cfgDir: t.TempDir(), dataDir: t.TempDir()}
	held := func() *chatImages {
		return &chatImages{store: attach.NewStore(t.TempDir()), refuse: ownerReadGuard(c, &pluginFlags{})}
	}
	plain, spaced := pngFile(t, dir, "shot.png"), pngFile(t, dir, "my new  shot.png")
	for _, tc := range []struct{ arg, name string }{
		{plain, "shot.png"},
		{"  " + spaced + " ", "my new  shot.png"},
		{`"` + spaced + `"`, "my new  shot.png"},
		{"'" + spaced + "'", "my new  shot.png"},
	} {
		p := held()
		said, ran := p.attach(ctx, tc.arg)
		if want := "attached " + tc.name + " 12×9"; !ran || said != want {
			t.Errorf("%q said %q (%v), want %q", tc.arg, said, ran, want)
		}
		if req := p.next(agent.TurnRequest{UserQuery: "q"}); req.UserQuery != "q" || len(req.Images) != 1 || req.Images[0].Name != tc.name {
			t.Errorf("%q: the next request is %+v", tc.arg, req)
		}
		if req := p.next(agent.TurnRequest{}); len(req.Images) != 0 {
			t.Errorf("%q: the images were handed over twice", tc.arg)
		}
	}

	text, secret := filepath.Join(dir, "text.png"), filepath.Join(c.dataDir, "episodes.db")
	for _, p := range []string{text, secret} {
		if err := os.WriteFile(p, []byte("just words"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	const usage = "usage: /image <full path to an image file on the computer running Tenant>"
	for _, tc := range []struct {
		arg, want string
		logged    int
	}{
		{"", usage, 0},
		{`""`, usage, 0},
		{"shot.png", "shot.png: not attached: give the full path", 0},
		{filepath.Join(dir, "none.png"), "none.png: not attached: there is no such file", 0},
		{dir, filepath.Base(dir) + ": not attached: not a file", 0},
		{text, "text.png: not attached: not an image (png, jpeg, gif, webp or HEIC)", 0},
		{secret, "episodes.db: not attached: refused: " + secret + " holds secrets or is a database Tenant keeps open", 1},
	} {
		events, p := captureChannelEvents(t), held()
		if said, ran := p.attach(ctx, tc.arg); ran || !strings.HasPrefix(said, tc.want) || (tc.logged == 0 && said != tc.want) {
			t.Errorf("%q said %q (%v), want %q", tc.arg, said, ran, tc.want)
		}
		got := events.matching(dashboard.ActionFailed, "")
		if len(got) != tc.logged {
			t.Errorf("%q: %d failures logged, want %d", tc.arg, len(got), tc.logged)
		} else if tc.logged == 1 {
			if action := eventField(got[0], "action"); action.Text() != "chat image" {
				t.Errorf("logged action %q", action.Text())
			}
		}
		if len(p.next(agent.TurnRequest{}).Images) != 0 {
			t.Errorf("%q: a refused file is held", tc.arg)
		}
	}
	if said, ran := (&chatImages{}).attach(ctx, plain); ran || said != "images can't be attached here" {
		t.Errorf("without a store: %q (%v)", said, ran)
	}

	p := held()
	for i := range maxChatImages {
		if said, ran := p.attach(ctx, pngFile(t, dir, fmt.Sprintf("%d.png", i))); !ran {
			t.Fatalf("image %d: %q", i, said)
		}
	}
	missing := filepath.Join(dir, "ninth.png")
	if said, ran := p.attach(ctx, missing); ran || said != "ninth.png: not attached: 8 images are already waiting for your next message" {
		t.Errorf("a ninth image: %q (%v)", said, ran)
	}
	if n := len(p.next(agent.TurnRequest{}).Images); n != maxChatImages {
		t.Errorf("%d images were held, want %d", n, maxChatImages)
	}
}
