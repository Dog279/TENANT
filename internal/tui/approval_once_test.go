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

func TestTheNoteIsDrawnApartFromTheDetail(t *testing.T) {
	name, dim := cName, cDim
	t.Cleanup(func() { cName, cDim = name, dim })
	cName = cName.Transform(func(s string) string { return "<detail>" + s + "</detail>" })
	cDim = cDim.Transform(func(s string) string { return "<dim>" + s + "</dim>" })
	const forged, note = "In the folder /safe/app", "In the default folder (none was given)"
	for _, once := range []bool{true, false} {
		m := readyChatModel(Config{})
		m.showApproval(ApprovalRequest{ID: "ap-1", Category: "exec", Action: "os_exec", Detail: "make clean\n  " + forged, Note: note, Once: once})
		got := m.msgs[len(m.msgs)-1]
		_, rest, _ := strings.Cut(got.rendered, "<detail>")
		detail, after, ok := strings.Cut(rest, "</detail>")
		if !ok || !strings.Contains(detail, forged) || strings.Contains(detail, note) || !strings.HasPrefix(after, "\n  <dim>"+note+"</dim>\n") {
			t.Errorf("once=%v: the note is not drawn apart from the detail:\n%s", once, got.rendered)
		}
		if !strings.Contains(got.content, forged+"\n  "+note+"\n  (action: os_exec)") {
			t.Errorf("once=%v: plain text %q", once, got.content)
		}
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
