package main

import (
	"context"
	"io"
	"log/slog"
	"os"
	"slices"
	"testing"
	"time"

	"tenant/internal/agent"
	"tenant/internal/dashboard"
	"tenant/internal/memory/archive"
	"tenant/internal/memory/working"
)

var chatSessionsBase = time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)

func newDashChatSessions(t *testing.T, current string) (dashChatSessions, *agent.Agent) {
	t.Helper()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	c := &commonFlags{backend: "echo", agent: "main", dataDir: t.TempDir(), cfgDir: t.TempDir()}
	router, err := buildRouter(c, log)
	if err != nil {
		t.Fatal(err)
	}
	st, closeStores, err := openStores(c)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(closeStores)
	for i, id := range []string{"sess_a", "sess_b", "sess_c"} {
		for j, e := range []archive.Event{{Role: "user", Content: "question in " + id}, {Role: "assistant", Content: "answer in " + id}} {
			e.Timestamp = chatSessionsBase.Add(time.Duration(i)*time.Hour + time.Duration(j)*time.Minute)
			e.AgentID, e.SessionID, e.Origin = "main", id, archive.OriginOperator
			if err := st.archive.Append(e); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := st.archive.Flush(); err != nil {
		t.Fatal(err)
	}
	ag, err := agent.New(agent.Config{
		AgentID: "main", SessionID: current, Router: router, Working: working.New(), Archive: st.archive, Origin: archive.OriginOperator,
		Episodic: st.episodic, Tools: newToolMux(), Dispatcher: newToolMux(), Logger: log,
	})
	if err != nil {
		t.Fatal(err)
	}
	return dashChatSessions{ix: archive.NewSessionIndex(st.archive, c.agent), ag: ag}, ag
}

func TestDashChatSessions_MapsTheList(t *testing.T) {
	d, _ := newDashChatSessions(t, "sess_b")
	infos, err := d.ix.List(30)
	if err != nil || len(infos) != 3 {
		t.Fatalf("the index lists %+v, %v; want three sessions", infos, err)
	}
	size := d.ag.Continuation(context.Background())
	row := func(i int, id, title string, hours int) dashboard.ChatSession {
		return dashboard.ChatSession{
			ID: id, Title: title, Used: chatSessionsBase.Add(time.Duration(hours)*time.Hour + time.Minute),
			Messages: 2, Tokens: size(infos[i]), Current: id == "sess_b",
		}
	}
	want := []dashboard.ChatSession{
		row(0, "sess_c", "question in sess_c", 2),
		row(1, "sess_b", "question in sess_b", 1),
		row(2, "sess_a", "question in sess_a", 0),
	}
	got, err := d.Sessions()
	if err != nil || got[0].Tokens == 0 || !slices.Equal(got, want) {
		t.Fatalf("Sessions() = %+v, %v\nwant %+v", got, err, want)
	}

	if err := d.Rename("sess_a", "Garden plans"); err != nil {
		t.Fatal(err)
	}
	want[2].Title = "Garden plans"
	got, err = d.Sessions()
	if err != nil || len(got) != 3 {
		t.Fatalf("after the rename: %+v, %v", got, err)
	}
	if !slices.Equal(got, want) {
		t.Errorf("after the rename: %+v\nwant %+v", got, want)
	}
	if err := d.Rename("sess_none", "x"); err == nil {
		t.Error("renaming a session that is not there gave no error")
	}
}

func TestConversationTitles_FollowConfigJSON(t *testing.T) {
	d, _ := newDashChatSessions(t, "sess_b")
	if err := d.ix.SetAgentTitle("sess_a", "Garden plans", 2); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	write := func(body string) {
		t.Helper()
		if body == "" {
			if err := os.Remove(launchConfigPath(dir)); err != nil {
				t.Fatal(err)
			}
			return
		}
		if err := os.WriteFile(launchConfigPath(dir), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	d.titles = followTitles(dir, &launchConfig{})
	for _, c := range []struct {
		body string
		on   bool
	}{
		{`{}`, true}, {`{"conversation_titles":false}`, false}, {`{cut`, false}, {``, false}, {`{"conversation_titles":true}`, true}, {`{cut`, true},
	} {
		write(c.body)
		want := "question in sess_a"
		if c.on {
			want = "Garden plans"
		}
		got, err := d.Sessions()
		if err != nil || len(got) != 3 || got[2].Title != want || d.titles() != c.on {
			t.Errorf("config.json %s: titles on %v, list %+v, %v; want on %v and %q", c.body, d.titles(), got, err, c.on, want)
		}
	}
	off := false
	write(`{cut`)
	if followTitles(dir, &launchConfig{ConversationTitles: &off})() {
		t.Error("titles that were off at the start are on while config.json cannot be read")
	}
}
