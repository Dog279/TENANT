package approval

import (
	"context"
	"fmt"
	"testing"

	"tenant/internal/agent"
	"tenant/internal/control"
	"tenant/internal/logs/catalog"
	"tenant/internal/logs/event/eventtest"
)

func TestAScriptsApprovalRecordsSayScript(t *testing.T) {
	for _, fromScript := range []bool{false, true} {
		rec := eventtest.Capture(t)
		b := NewDiscordBroker(nil, nil)
		var shown string
		b.SetAsk(func(_ context.Context, req control.ApprovalRequest) control.ApprovalDecision {
			shown = req.Detail
			return control.ApproveOnce
		})
		ctx := context.Background()
		if fromScript {
			ctx = agent.MarkFromScript(ctx)
		}
		b.Confirm(ctx, "write_x", "write /tmp/a")
		callers, details := map[uint32]string{}, map[uint32]string{}
		for _, e := range rec.Events() {
			if e.Provider != catalog.ApprovalAsk.Spec().Provider {
				continue
			}
			for _, f := range e.Data {
				switch f.Key {
				case "caller":
					callers[e.ID] = fmt.Sprint(f.Value)
				case "detail":
					details[e.ID] = fmt.Sprint(f.Value)
				}
			}
		}
		want := ""
		if fromScript {
			want = "script"
		}
		for _, id := range []uint32{catalog.ApprovalAsk.Spec().ID, catalog.ApprovalYes.Spec().ID} {
			if callers[id] != want || details[id] != "write /tmp/a" {
				t.Errorf("script %v: record %d has caller %q, detail %q", fromScript, id, callers[id], details[id])
			}
		}
		if fromScript != (shown == "[from a script] write /tmp/a") {
			t.Errorf("script %v: the prompt showed %q", fromScript, shown)
		}
	}
}

func TestAnAnsweredApprovalsRunRecordSaysScript(t *testing.T) {
	for _, fromScript := range []bool{false, true} {
		b := newTestBroker(testLog())
		got := runApprovals(func(ctx context.Context) {
			if fromScript {
				ctx = agent.MarkFromScript(ctx)
			}
			id, done := confirmAsync(t, b, ctx, "os_exec")
			b.Resolve(id, control.ApproveOnce)
			<-done
		})
		want := ""
		if fromScript {
			want = "script"
		}
		if len(got) != 1 || got[0].Outcome != "approved" || got[0].Via != want {
			t.Errorf("script %v: run record approvals = %+v, want one approved with via %q", fromScript, got, want)
		}
	}
}
