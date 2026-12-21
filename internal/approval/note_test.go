package approval

import (
	"context"
	"testing"

	"tenant/internal/agent"
	"tenant/internal/control"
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
