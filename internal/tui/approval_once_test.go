package tui

import (
	"strings"
	"testing"

	"tenant/internal/agent"
)

func TestApprovalPromptShowsTheNote(t *testing.T) {
	m := readyChatModel(Config{})
	m.applyEvent(agent.Event{Kind: agent.EventApprovalPending,
		Approval: &agent.ApprovalEvent{ID: "ap-1", Category: "exec", Action: "os_exec", Detail: "make", Note: "In the folder /srv\x1b[2J"}})
	if got := m.msgs[len(m.msgs)-1].content; !strings.Contains(got, "\n  make\n  In the folder /srv") || strings.Contains(got, "\x1b[2J") {
		t.Errorf("prompt %q", got)
	}
}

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
			m.pending[0].Reply = reply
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
