package approval

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"

	"tenant/internal/agent"
	"tenant/internal/control"
	"tenant/internal/logs"
	"tenant/internal/model"
)

func TestARequestCarriesItsNoteBesideTheDetail(t *testing.T) {
	const note = "In the folder /srv/app"
	ctx := model.WithAskNote(context.Background(), note)
	b := newTestBroker(testLog())
	b.SetRules(NewRules())
	var events []agent.ApprovalEvent
	b.SetEvents(func(e agent.Event) { events = append(events, *e.Approval) })
	done := make(chan bool)
	go func() { done <- b.Confirm(ctx, "os_exec", "make test") }()
	req := <-b.Requests()
	if p := b.Pending(); len(p) != 1 || p[0].Note != note || p[0].Detail != "make test" || req.Note != note || req.Detail != "make test" {
		t.Errorf("request %+v, pending %+v", req, p)
	}
	b.Resolve(req.ID, control.ApproveAlways)
	if !<-done {
		t.Fatal("not approved")
	}
	for _, e := range events {
		if e.Note != note || e.Detail != "make test" {
			t.Errorf("event %+v", e)
		}
	}
	if len(events) != 2 {
		t.Errorf("%d events, want the request and its answer", len(events))
	}
	if !b.Confirm(model.WithAskNote(context.Background(), "In the folder /elsewhere"), "os_exec", "make test") {
		t.Error("the note changed what the saved rule matches")
	}
}

func TestTheShownNoteIsInNoRecord(t *testing.T) {
	const shown, kept = `Types 12 bytes and Enter into "sudo -S id": "hunter2horse"`, `Types 12 bytes and Enter into "sudo -S id"`
	read := securityLog(t, logs.Options{}, testChainKey)
	b := newTestBroker(testLog())
	b.SetRules(NewRules())
	var feed []string
	var live []string
	b.SetEvents(func(e agent.Event) {
		live = append(live, e.Approval.Note)
		entry, ok := agent.EntryFor(e)
		if !ok {
			t.Error("an approval is not in the feed")
		}
		feed = append(feed, fmt.Sprint(entry))
	})
	var cards []string
	runs := runApprovals(func(ctx context.Context) {
		ctx = model.WithAskNotes(ctx, shown, kept)
		done := make(chan bool, 1)
		go func() { done <- b.Confirm(ctx, "os_exec", "os_process write p1") }()
		id := waitPending(t, b)
		cards = append(cards, b.Pending()[0].Note, (<-b.Requests()).Note)
		b.Resolve(id, control.ApproveOnce)
		<-done
		b.SetPermission(CatExec, "allow")
		b.Confirm(ctx, "os_exec", "os_process write p1")
		b.SetPermission(CatExec, "ask")
		b.SetAsk(func(_ context.Context, req control.ApprovalRequest) control.ApprovalDecision {
			cards = append(cards, req.Note)
			return control.DenyOnce
		})
		b.Confirm(ctx, "os_exec", "os_process write p1")
	})
	if want := []string{shown, shown, shown}; !slices.Equal(cards, want) || !slices.Equal(live, append(want, shown)) {
		t.Errorf("the cards show %q and the live events %q", cards, live)
	}
	const with = " note=" + kept + model.MoreWasShown
	wantRecords(t, read("security"), []string{"note"}, "4101 agent@local"+with, "4102 operator@tui"+with, "4106 operator@tui",
		"4102 tenant@local"+with, "4106 operator@tui", "4101 agent@local"+with, "4103 tenant@local"+with)
	if len(feed) != 4 || len(runs) != 3 {
		t.Errorf("%d feed entries and %d run records", len(feed), len(runs))
	}
	for _, r := range runs {
		feed = append(feed, r.Note)
	}
	for _, s := range feed {
		if !strings.Contains(s, kept+model.MoreWasShown) || strings.Contains(s, "hunter2horse") {
			t.Errorf("a stored record reads %q", s)
		}
	}
}

func TestTheRecordsHoldTheNote(t *testing.T) {
	read := securityLog(t, logs.Options{}, testChainKey)
	b := newTestBroker(testLog())
	b.SetRules(NewRules())
	runs := runApprovals(func(ctx context.Context) {
		ctx = model.WithAskNote(ctx, "In the folder /srv/app")
		ask := func(answer func(id string)) {
			done := make(chan bool, 1)
			go func() { done <- b.Confirm(ctx, "os_exec", "make test") }()
			answer(waitPending(t, b))
			<-done
		}
		ask(func(id string) { b.Resolve(id, control.ApproveOnce) })
		ask(func(id string) { b.Resolve(id, control.DenyOnce) })
		ask(func(string) { b.DenyAll() })
		ask(func(id string) { b.Resolve(id, control.Expired) })
		b.SetPermission(CatExec, "allow")
		b.Confirm(ctx, "os_exec", "make test")
		b.SetAsk(func(context.Context, control.ApprovalRequest) control.ApprovalDecision { return control.ApproveOnce })
		b.SetPermission(CatExec, "ask")
		b.Confirm(ctx, "os_exec", "make test")
		b.Confirm(model.WithAskNote(ctx, ""), "os_exec", "make test")
	})
	const with = " detail=make test note=In the folder /srv/app"
	wantRecords(t, read("security"), []string{"detail", "note"},
		"4101 agent@local"+with, "4102 operator@tui"+with,
		"4101 agent@local"+with, "4103 operator@tui"+with,
		"4101 agent@local"+with, "4104 tenant@local"+with,
		"4101 agent@local"+with, "4105 operator@tui"+with,
		"4106 operator@tui", "4102 tenant@local"+with, "4106 operator@tui",
		"4101 agent@local"+with, "4102 tenant@local"+with,
		"4101 agent@local detail=make test", "4102 tenant@local detail=make test")
	if len(runs) != 7 {
		t.Fatalf("%d approvals in the run record, want 7", len(runs))
	}
	for i, a := range runs {
		if want := map[bool]string{true: "In the folder /srv/app"}[i < 6]; a.Note != want || a.Detail != "make test" {
			t.Errorf("run approval %d: %+v", i, a)
		}
	}
}
