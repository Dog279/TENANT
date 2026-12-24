package dashboard

import (
	"context"
	"strconv"
	"strings"

	"tenant/internal/agent"
	"tenant/internal/cmdreg"
)

type ChatControl struct {
	Context  func() agent.ContextReport
	Commands cmdreg.ChatHost
	Next     func(agent.TurnRequest) agent.TurnRequest
	Held     func() int
	Drop     func()
}

type ContextView struct {
	Known, Exact, Busy, CanCompact, CanClear bool
	Pct                                      int
	PctText, Used, Limit                     string
	Parts                                    []ContextPart
	CompactAt, CompactLeft, Compacted        string
}

type ContextPart struct {
	Class, Label, Tokens string
	N                    int
}

func (s *Server) SetChat(c ChatControl) { s.chat, s.coord.next = c, c.Next }

func (s *Server) turnRunning() bool {
	if busy, _ := s.coord.busy(); busy || s.job.running() {
		return true
	}
	if l, ok := s.agent.(liveness); ok {
		active, _ := l.ActiveTurn()
		return active
	}
	return false
}

func (s *Server) contextView(r agent.ContextReport) *ContextView {
	v := &ContextView{Known: r.Known, Exact: r.Exact, Busy: s.turnRunning(), CanCompact: s.chat.Commands.Compact != nil, Used: thousands(int64(r.Used))}
	_, v.CanClear = s.agent.(conversationClearer)
	if r.Limit > 0 {
		v.Limit = thousands(int64(r.Limit))
		v.Pct = int(min(100, max(0, int64(r.Used)*100/int64(r.Limit))))
		switch {
		case !r.Known:
		case r.Used > 0 && v.Pct == 0:
			v.PctText = "<1%"
		default:
			v.PctText = strconv.Itoa(v.Pct) + "%"
		}
	}
	if r.CompactAt != 0 {
		v.CompactAt, v.CompactLeft = thousands(int64(r.CompactAt)), thousands(int64(r.CompactLeft))
	}
	if !r.Compacted.IsZero() {
		v.Compacted = r.Compacted.Local().Format("Jan 2 15:04")
	}
	v.Parts = []ContextPart{
		{Class: "p-conv", Label: "Conversation", N: r.Conversation},
		{Class: "p-tools", Label: "Tools", N: r.Tools},
		{Class: "p-sys", Label: "Instructions", N: r.System},
		{Class: "p-soul", Label: "Personality", N: r.Soul},
		{Class: "p-skills", Label: "Skills", N: r.Skills},
		{Class: "p-facts", Label: "Facts", N: r.Facts},
		{Class: "p-past", Label: "Past conversations", N: r.Episodes},
		{Class: "p-reply", Label: "Kept for the answer", N: r.Reply},
		{Class: "p-free", Label: "Free", N: r.Free},
	}
	for i := range v.Parts {
		v.Parts[i].Tokens = thousands(int64(v.Parts[i].N))
	}
	return v
}

func (v ContextView) BarLabel() string {
	var out []string
	for _, p := range v.Parts {
		if p.N > 0 {
			out = append(out, p.Label+" "+p.Tokens)
		}
	}
	return strings.Join(out, ", ")
}

func (s *Server) ctxHTML(r agent.ContextReport) string {
	v := s.contextView(r)
	out := ""
	for _, name := range []string{"chat-meter", "chat-ctx"} {
		h, err := part(s.tmpl.chat, name, v)
		if err != nil {
			RenderFailed.Log(context.Background(), "page", name, "err", err)
			return ""
		}
		out += h
	}
	return out
}

func (s *Server) ctxSync(cs *chatStream) [][]byte {
	if s.chat.Context == nil {
		return nil
	}
	r := s.chat.Context()
	if cs.ctxSent && cs.ctx == r {
		return nil
	}
	cs.ctxSent, cs.ctx = true, r
	return [][]byte{patchElements("", "", s.ctxHTML(r))}
}

func (cs *chatStream) busyPatch(busy bool) [][]byte {
	if cs.told && cs.busy == busy {
		return nil
	}
	cs.told, cs.busy = true, busy
	return [][]byte{[]byte("event: datastar-patch-signals\ndata: signals {\"_busy\":" + strconv.FormatBool(busy) + "}\n\n")}
}
