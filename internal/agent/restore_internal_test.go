package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"tenant/internal/memory/archive"
	"tenant/internal/memory/working"
	"tenant/internal/model"
)

var (
	restoreTS     = time.Date(2026, 5, 21, 12, 0, 0, 0, time.UTC)
	secretLabel   = []model.InfoFlowLabel{{Sensitivity: model.SensitivitySensitive, Provenance: model.ProvenanceVault}}
	outsideLabel  = []model.InfoFlowLabel{{Sensitivity: model.SensitivityUntrusted, Provenance: model.ProvenanceRemoteMCP}}
	untrackedOnly = []model.InfoFlowLabel{{Sensitivity: "public", Provenance: model.ProvenanceWiki}}
)

func plainView(content string, _ []model.InfoFlowLabel, _ string) string { return content }

func fromDisk(t *testing.T, ev archive.Event) archive.Event {
	t.Helper()
	raw, err := json.Marshal(ev)
	if err != nil {
		t.Fatal(err)
	}
	var out archive.Event
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func toolEvent(id, content string, labels []model.InfoFlowLabel) archive.Event {
	return archive.Event{Timestamp: restoreTS, Role: "tool", ToolResult: &archive.ToolResult{CallID: id, Content: content, Labels: labels}}
}

func with(ev archive.Event, meta map[string]any) archive.Event {
	ev.Metadata = meta
	return ev
}

func TestRestoreMessage(t *testing.T) {
	shot := model.Image{Path: "/data/shot.png", MIME: "image/png", Width: 800, Height: 600, Name: "shot.png"}
	const shotNote = "[image: shot.png 800×600, saved at /data/shot.png; no longer shown]"
	failed := toolEvent("c1", "no such file", nil)
	failed.ToolResult.IsError = true
	user := func(text string, meta map[string]any) archive.Event {
		return archive.Event{Timestamp: restoreTS, Role: "user", Content: text, Metadata: meta}
	}
	marks := map[string]any{"source": "ui", "component": "call_9", "kind": "form"}
	withPicture := imagesMeta([]model.Image{shot})
	withPicture["source"], withPicture["n"] = "ui", 3
	calls := []archive.ToolCall{
		{ID: "c1", Name: "os_read", Arguments: json.RawMessage(`{"path":"a"}`)},
		{ID: "", Name: "os_read"}, {ID: "c2", Name: ""}, {ID: "c3", Name: "now"},
	}
	for _, tc := range []struct {
		name string
		ev   archive.Event
		want *working.Message
	}{
		{"user", user("hi", nil), &working.Message{Role: "user", Content: "hi"}},
		{"user, component marks", user("Name: Ada", marks), &working.Message{Role: "user", Content: "Name: Ada", Meta: marks}},
		{"user, picture", user("look", withPicture), &working.Message{Role: "user", Content: "look\n" + shotNote, Meta: map[string]any{"source": "ui"}}},
		{"user, only a picture", user("", imagesMeta([]model.Image{shot})), &working.Message{Role: "user", Content: shotNote}},
		{"user, empty", user("", nil), nil},
		{"judge nudge", user("run the tests", map[string]any{"kind": "judge_nudge"}),
			&working.Message{Role: "user", Content: "[A check of your answer] run the tests", Meta: map[string]any{"kind": "judge_nudge"}}},
		{"judge nudge, empty", user("", map[string]any{"kind": "judge_nudge"}), nil},
		{"assistant", archive.Event{Timestamp: restoreTS, Role: "assistant", Content: "reading", ToolCalls: calls},
			&working.Message{Role: "assistant", Content: "reading", ToolCalls: []model.ToolCall{
				{ID: "c1", Name: "os_read", Arguments: json.RawMessage(`{"path":"a"}`)}, {ID: "c3", Name: "now", Arguments: json.RawMessage("{}")}}}},
		{"assistant, empty", archive.Event{Role: "assistant"}, nil},
		{"assistant, no usable call", archive.Event{Role: "assistant", ToolCalls: []archive.ToolCall{{Name: "now"}}}, nil},
		{"tool", toolEvent("c1", "out", nil), &working.Message{Role: "tool", ToolCallID: "c1", Content: "out"}},
		{"tool, error", failed, &working.Message{Role: "tool", ToolCallID: "c1", Content: "no such file", ToolError: true}},
		{"tool, labels", toolEvent("c1", "key", secretLabel), &working.Message{Role: "tool", ToolCallID: "c1", Content: "key", Meta: map[string]any{"infoflow_labels": secretLabel}}},
		{"tool, picture", with(toolEvent("c1", "", nil), imagesMeta([]model.Image{shot})), &working.Message{Role: "tool", ToolCallID: "c1", Content: shotNote}},
		{"tool, from a script", with(toolEvent("c1", "out", nil), map[string]any{"via": "script"}), nil},
		{"tool, no result", archive.Event{Role: "tool"}, nil},
		{"tool, no call id", toolEvent("", "out", nil), nil},
		{"session name", archive.Event{Role: "system", Metadata: map[string]any{"kind": archive.SessionTitleKind, "title": "x"}}, nil},
		{"stop marker", archive.Event{Role: "system", Content: "stopped", Metadata: map[string]any{"kind": "turn_interrupted"}}, nil},
		{"unknown role", archive.Event{Role: "developer", Content: "x"}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ev := fromDisk(t, tc.ev)
			if len(tc.ev.ToolCalls) > 0 {
				ev = tc.ev
			}
			got, ok := restoreMessage(ev, plainView)
			if ok != (tc.want != nil) {
				t.Fatalf("restored = %v, want %v (%+v)", ok, tc.want != nil, got)
			}
			if !ok {
				return
			}
			tc.want.Timestamp = restoreTS
			if !reflect.DeepEqual(got, *tc.want) {
				t.Errorf("got  %#v\nwant %#v", got, *tc.want)
			}
		})
	}
}

func TestRestoreMessage_ResultKeepsItsLabelsAndIsCut(t *testing.T) {
	ev := fromDisk(t, toolEvent("c7", strings.Repeat("x", 400), secretLabel))
	view := func(content string, labels []model.InfoFlowLabel, callID string) string {
		body, note := contextView(content, 50, hasSensitiveLabel(labels), callID)
		return body + note
	}
	m, ok := restoreMessage(ev, view)
	if !ok || !markedSensitive(m.Meta) {
		t.Fatalf("restored %v, meta %#v: the label must come back typed", ok, m.Meta)
	}
	body, note, found := strings.Cut(m.Content, "\n")
	if !found || body != strings.Repeat("x", 200) || !strings.Contains(note, `recall(call_id="c7", offset=200)`) {
		t.Errorf("the cut view = %q", m.Content)
	}
	if m, _ := restoreMessage(fromDisk(t, toolEvent("c8", "x", outsideLabel)), plainView); !hasSensitiveLabel(m.Meta["infoflow_labels"].([]model.InfoFlowLabel)) {
		t.Errorf("content from outside lost its label: %#v", m.Meta)
	}
}

func TestRestoredImages(t *testing.T) {
	var many []model.Image
	for i := range 40 {
		many = append(many, model.Image{Path: fmt.Sprintf("/data/%d.png", i), MIME: "image/png"})
	}
	read := func(imgs ...model.Image) []model.Image {
		return restoredImages(fromDisk(t, archive.Event{Metadata: imagesMeta(imgs)}).Metadata)
	}
	if got := read(many...); len(got) != 16 || got[0].Path != "/data/0.png" || got[15].Path != "/data/15.png" {
		t.Errorf("%d of 40 pictures kept, want the first 16", len(got))
	}
	long := strings.Repeat("p", restoreMaxPath)
	got := read(model.Image{Name: "no path"}, model.Image{Path: long + "p"}, model.Image{Path: long}, model.Image{Path: "/a", Name: strings.Repeat("é", 200), Labels: secretLabel})
	if len(got) != 2 || got[0].Path != long || got[1].Path != "/a" {
		t.Fatalf("kept %d pictures, want the two with a usable path", len(got))
	}
	if got[1].Name != strings.Repeat("é", 127) || !reflect.DeepEqual(got[1].Labels, secretLabel) {
		t.Errorf("name %d bytes, labels %v", len(got[1].Name), got[1].Labels)
	}
	for _, bad := range []any{nil, "x", 3.0, []any{"x"}, map[string]any{"path": "/a"}, []any{map[string]any{"path": 7.0}}, func() {}} {
		if got := restoredImages(map[string]any{"images": bad}); got != nil {
			t.Errorf("images %T gave %v", bad, got)
		}
	}
}

func call(ids ...string) working.Message {
	m := working.Message{Role: "assistant", Timestamp: restoreTS}
	for _, id := range ids {
		m.ToolCalls = append(m.ToolCalls, model.ToolCall{ID: id, Name: "now", Arguments: json.RawMessage("{}")})
	}
	return m
}

func answer(id, text string) working.Message {
	return working.Message{Role: "tool", ToolCallID: id, Content: text}
}

func TestPairToolCalls(t *testing.T) {
	ask, done := working.Message{Role: "user", Content: "go"}, working.Message{Role: "assistant", Content: "done"}
	cut := func(id string) working.Message {
		return working.Message{Role: "tool", ToolCallID: id, ToolError: true, Timestamp: restoreTS,
			Content: "interrupted: this tool call has no result on record. The task was cut off before it finished, so it may or may not have taken effect. Check before you repeat it."}
	}
	type list = []working.Message
	for _, tc := range []struct {
		name              string
		in, want          list
		repaired, dropped int
	}{
		{"nothing", nil, list{}, 0, 0},
		{"complete", list{ask, call("a", "b"), answer("a", "1"), answer("b", "2"), done}, list{ask, call("a", "b"), answer("a", "1"), answer("b", "2"), done}, 0, 0},
		{"no result, at the end", list{ask, call("a")}, list{ask, call("a"), cut("a")}, 1, 0},
		{"no result, then a message", list{ask, call("a"), ask, done}, list{ask, call("a"), cut("a"), ask, done}, 1, 0},
		{"one of two", list{ask, call("a", "b"), answer("b", "2"), done}, list{ask, call("a", "b"), cut("a"), answer("b", "2"), done}, 1, 0},
		{"orphan", list{answer("z", "0"), ask, answer("y", "0"), done}, list{ask, done}, 0, 2},
		{"unknown id in the run", list{call("a"), answer("z", "0"), answer("a", "1")}, list{call("a"), answer("a", "1")}, 0, 1},
		{"result after a user message", list{call("a"), ask, answer("a", "late")}, list{call("a"), cut("a"), ask}, 1, 1},
		{"duplicate result", list{call("a"), answer("a", "1"), answer("a", "again")}, list{call("a"), answer("a", "1")}, 0, 1},
		{"out of order", list{call("a", "b"), answer("b", "2"), answer("a", "1")}, list{call("a", "b"), answer("a", "1"), answer("b", "2")}, 0, 0},
		{"an id used twice", list{call("a"), answer("a", "1"), call("a"), answer("a", "2")}, list{call("a"), answer("a", "1"), call("a"), answer("a", "2")}, 0, 0},
		{"an id twice in one message", list{call("a", "a"), answer("a", "1"), answer("a", "2")}, list{call("a", "a"), answer("a", "1"), answer("a", "2")}, 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, repaired, dropped := pairToolCalls(tc.in)
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("got  %+v\nwant %+v", got, tc.want)
			}
			if repaired != tc.repaired || dropped != tc.dropped {
				t.Errorf("repaired %d, dropped %d, want %d and %d", repaired, dropped, tc.repaired, tc.dropped)
			}
		})
	}
}

func TestFromFirstUser(t *testing.T) {
	ask, done := working.Message{Role: "user", Content: "go"}, working.Message{Role: "assistant", Content: "done"}
	if got := fromFirstUser([]working.Message{done, answer("a", "1"), ask, done, ask}); !reflect.DeepEqual(got, []working.Message{ask, done, ask}) {
		t.Errorf("got %+v", got)
	}
	if got := fromFirstUser([]working.Message{done, done}); len(got) != 0 {
		t.Errorf("no user message, yet %+v", got)
	}
}

func TestKeepSeeds_LastSixteen(t *testing.T) {
	var seeds []flowSeed
	for i := range 20 {
		seeds = keepSeeds(seeds, fromDisk(t, toolEvent("c", fmt.Sprint(i), outsideLabel)))
	}
	if len(seeds) != 16 || seeds[0].content != "4" || seeds[15].content != "19" {
		t.Fatalf("%d seeds, want the last 16 of 20", len(seeds))
	}
	for _, ev := range []archive.Event{
		toolEvent("c", "plain", nil), toolEvent("c", "public", untrackedOnly),
		{Role: "tool"}, {Role: "user", Content: "hi"}, {Role: "assistant", Content: "hello"},
	} {
		if got := keepSeeds(nil, ev); len(got) != 0 {
			t.Errorf("%s %+v left seeds %+v", ev.Role, ev.ToolResult, got)
		}
	}
	script := with(toolEvent("c", "from a script", secretLabel), map[string]any{"via": "script"})
	picture := with(toolEvent("c", "shot", secretLabel), imagesMeta([]model.Image{{Path: "/data/a.png", Name: "a.png", Labels: secretLabel}, {Path: "/data/b.png"}}))
	seeds = keepSeeds(keepSeeds(seeds, fromDisk(t, script)), fromDisk(t, picture))
	want := []flowSeed{{secretLabel, "from a script"}, {secretLabel, "shot"}, {secretLabel, "/data/a.png\na.png"}}
	if len(seeds) != 16 || !reflect.DeepEqual(seeds[13:], want) {
		t.Errorf("newest seeds = %+v, want %+v", seeds[13:], want)
	}
}

func TestLoadSession_ClipsOldest(t *testing.T) {
	dir := t.TempDir()
	w := archive.NewWriter(dir)
	for i := range 6 {
		ev := archive.Event{Timestamp: restoreTS.Add(time.Duration(i) * time.Second), AgentID: "me", SessionID: "s", Role: "user", Content: fmt.Sprintf("%04d", i)}
		if err := w.Append(ev); err != nil {
			t.Fatal(err)
		}
	}
	a := &Agent{cfg: Config{AgentID: "me", Archive: w}}
	const each = len("user") + 4
	for _, tc := range []struct {
		name        string
		lim         restoreLimits
		first       string
		kept, clips int
	}{
		{"under both", restoreLimits{6, 6 * each}, "0000", 6, 0},
		{"messages", restoreLimits{4, 1 << 20}, "0002", 4, 2},
		{"bytes", restoreLimits{100, 3*each + 1}, "0003", 3, 3},
		{"one message over the size", restoreLimits{100, 1}, "0005", 1, 5},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, err := a.readSession(context.Background(), "s", plainView, tc.lim)
			if err != nil {
				t.Fatal(err)
			}
			if len(r.msgs) != tc.kept || r.clipped != tc.clips || r.msgs[0].Content != tc.first || r.msgs[len(r.msgs)-1].Content != "0005" {
				t.Errorf("kept %d from %q, clipped %d; want %d from %q, clipped %d", len(r.msgs), r.msgs[0].Content, r.clipped, tc.kept, tc.first, tc.clips)
			}
		})
	}
}

func TestSwitchSession_Resets(t *testing.T) {
	a := &Agent{cfg: Config{Working: working.New(), SessionID: "old"}, compaction: newCompactionHysteresis(), stickyTools: []string{"now"},
		previousRoute: "small", stickyRoute: "big", routeContextKnown: true}
	a.cfg.Working.Append(working.Message{Role: "user", Content: "old"})
	a.Interject("queued")
	if !a.compaction.shouldCompact(1) {
		t.Fatal("the hysteresis did not arm")
	}
	a.switchSession("new", []working.Message{{Role: "user", Content: "first"}, {Role: "assistant", Content: "second"}})
	if msgs := a.cfg.Working.Messages(); len(msgs) != 2 || msgs[0].Content != "first" {
		t.Errorf("messages = %+v", msgs)
	}
	if a.SessionID() != "new" || a.stickyTools != nil || a.hasInjections(nil) || a.compaction.shouldCompact(0.5) {
		t.Errorf("session %q, sticky %v, queued %v, or the hysteresis is still armed", a.SessionID(), a.stickyTools, a.hasInjections(nil))
	}
	if a.previousRoute != "" || a.stickyRoute != "" || a.routeContextKnown {
		t.Errorf("route state kept: %q %q %v", a.previousRoute, a.stickyRoute, a.routeContextKnown)
	}
}

func TestKeepSeeds_RepeatsAndBlanksTakeNoSlot(t *testing.T) {
	seeds := keepSeeds(nil, toolEvent("c", "a private file", secretLabel))
	for i := range 40 {
		content := "all systems normal"
		if i%2 == 1 {
			content = " \n"
		}
		seeds = keepSeeds(seeds, fromDisk(t, toolEvent("c", content, outsideLabel)))
	}
	if want := []flowSeed{{secretLabel, "a private file"}, {outsideLabel, "all systems normal"}}; !reflect.DeepEqual(seeds, want) {
		t.Errorf("seeds = %+v, want %+v", seeds, want)
	}
}

func TestKeepSeeds_WhatTheToolSaysItRead(t *testing.T) {
	seen := toolEvent("c", "the tool's own sentence", secretLabel)
	seen.ToolResult.Read = &archive.ToolRead{Labels: secretLabel, Text: "a window title"}
	if got := keepSeeds(nil, fromDisk(t, seen)); !reflect.DeepEqual(got, []flowSeed{{secretLabel, "a window title"}}) {
		t.Errorf("seeds = %+v, want the title alone", got)
	}
	seen.ToolResult.Read = &archive.ToolRead{Labels: secretLabel}
	if got := keepSeeds(nil, fromDisk(t, seen)); len(got) != 0 {
		t.Errorf("a call that read nothing left %+v", got)
	}
}

func TestRestored_ClipKeepsTheQuestion(t *testing.T) {
	ask := working.Message{Role: "user", Content: "do it"}
	nudge := working.Message{Role: "user", Content: "go on", Meta: map[string]any{"kind": "judge_nudge"}}
	say := func(s string) working.Message { return working.Message{Role: "assistant", Content: s} }
	for _, tc := range []struct {
		name    string
		in      []working.Message
		want    string
		clipped int
		asked   bool
	}{
		{"mid-task", []working.Message{ask, say("1"), say("2"), say("3")}, "do it,2,3", 1, false},
		{"a nudge is not the question", []working.Message{ask, say("1"), nudge, say("2")}, "do it,go on,2", 1, false},
		{"a whole exchange", []working.Message{ask, say("1"), {Role: "user", Content: "next"}, say("2")}, "next,2", 2, true},
		{"no question at all", []working.Message{say("1"), say("2"), nudge}, "go on", 2, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var r restored
			for _, m := range tc.in {
				r.add(m, restoreLimits{messages: 2, bytes: 1 << 20})
			}
			r.keepQuestion()
			var got []string
			for _, m := range r.msgs {
				got = append(got, m.Content)
			}
			if have := strings.Join(got, ","); have != tc.want || r.clipped != tc.clipped || (r.question != nil) != tc.asked {
				t.Errorf("kept %s, clipped %d, question %v; want %s, %d, %v", have, r.clipped, r.question, tc.want, tc.clipped, tc.asked)
			}
		})
	}
}

func TestNoteClipped_QuotesTheRequestLeftOut(t *testing.T) {
	a := &Agent{cfg: Config{Working: working.New()}}
	a.cfg.Working.Append(working.Message{Role: "user", Content: "next"})
	a.noteClipped(restored{clipped: 7, question: &working.Message{Content: strings.Repeat("é", 401)}})
	want := "next\n[This conversation was too long to reopen whole: 7 of its older messages are left out here. The last request among them: " + strings.Repeat("é", 400) + "…]"
	if got := a.cfg.Working.Messages()[0].Content; got != want {
		t.Errorf("got %q", got)
	}
}
