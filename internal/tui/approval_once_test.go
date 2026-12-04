package tui

import (
	"strings"
	"testing"

	"tenant/internal/agent"
)

// An action that is asked about every time (ApprovalRequest.Once) gets a
// prompt with no answer that would cover the next one, and "session" typed
// anyway is sent as the one-time yes it is. Any other action keeps the three
// answers. Both ways a request arrives are held to it: the channel, and the
// event that backs it up.
func TestAnActionAskedEveryTimeOffersNoStandingAnswer(t *testing.T) {
	for _, once := range []bool{true, false} {
		for name, deliver := range map[string]func(*model, chan ApprovalDecision){
			"channel": func(m *model, reply chan ApprovalDecision) {
				m.Update(approvalMsg(ApprovalRequest{ID: "ap-1", Category: "destructive", Action: "x", Detail: "click", Reply: reply, Once: once}))
			},
			"event": func(m *model, _ chan ApprovalDecision) {
				m.applyEvent(agent.Event{Kind: agent.EventApprovalPending,
					Approval: &agent.ApprovalEvent{ID: "ap-1", Category: "destructive", Action: "x", Detail: "click", Once: once}})
			},
		} {
			m := readyChatModel(Config{})
			reply := make(chan ApprovalDecision, 1)
			deliver(m, reply)
			if len(m.pending) != 1 {
				t.Fatalf("%s: pending = %+v, want the one request", name, m.pending)
			}
			var prompt string
			for _, msg := range m.msgs {
				if strings.Contains(msg.content, "approval needed") {
					prompt = msg.content
				}
			}
			if got := !strings.Contains(prompt, "/approve session") && strings.Contains(prompt, "asked every time"); got != once {
				t.Errorf("%s, once=%v: prompt %q; offers no standing answer = %v", name, once, prompt, got)
			}
			m.pending[0].Reply = reply // the event carries no reply channel
			m.resolveApproval("session")
			want := ApproveSession
			if once {
				want = ApproveOnce
			}
			if d := <-reply; d != want {
				t.Errorf("%s, once=%v: /approve session sent %v, want %v", name, once, d, want)
			}
		}
	}
}
