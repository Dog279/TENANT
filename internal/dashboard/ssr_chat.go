package dashboard

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"html/template"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"tenant/internal/agent"
	"tenant/internal/logs/event"
	"tenant/internal/md"
	"tenant/internal/memory/working"
	"tenant/internal/uicomp"
)

type chatPageData struct {
	layoutData
	Conversation string
	Transcript   []template.HTML
	Wait         template.HTML
	ClearNote    string
	Busy         bool
	Ctx          *ContextView
	Commands     []CommandView
	Sessions     bool
	Picker       *chatPicker
	Msg, Err     string
}

type conversationClearer interface{ ClearIdle() bool }

func (s *Server) clearNote() string {
	if _, ok := s.agent.(conversationClearer); !ok {
		return ""
	}
	if s.chats != nil {
		return chatClearListed
	}
	return chatClearForgets
}

func (s *Server) handleChatPage(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	d := chatPageData{layoutData: layoutData{Title: "Chat", Page: "chat"}, Conversation: s.conversation()}
	d.Sessions = s.chatOperator(r)
	if d.Sessions && q.Has("sessions") {
		d.Picker = s.chatPickerView(r.Context())
	}
	if q.Has("sessions") && r.Header.Get("Datastar-Request") != "" {
		s.formReply(w, r, "/chat", "", "", func() (string, error) { return part(s.tmpl.chat, "chat-sessions", d) })
		return
	}
	d.Msg, d.Err = issuedFlash(q)
	d.Transcript = s.transcriptHTML(chatExchanges)
	d.Wait = template.HTML(waitRows(s.coord.waiting()))
	d.ClearNote = s.clearNote()
	d.Busy = s.turnRunning()
	d.Commands = s.commandMenu()
	if s.chat.Context != nil {
		d.Ctx = s.contextView(s.chat.Context())
	}
	s.render(w, s.tmpl.chat, d)
}

func (s *Server) conversation() string {
	if c, ok := s.agent.(interface{ ConversationID() string }); ok {
		return c.ConversationID()
	}
	return ""
}

func clearedChat(id string) []byte {
	return patchElements("#chat-log:not(:has(#conv-"+id+"))", "inner",
		`<div class="msg sys" id="conv-`+id+`"><div class="dim">New conversation. Your agent no longer sees the earlier messages; its memory is kept.</div></div>`)
}

func chatLog(conv string, msgs []working.Message) string {
	var b strings.Builder
	b.WriteString(`<span id="conv-` + conv + `" hidden></span>`)
	for _, h := range transcriptCards(msgs, chatExchanges) {
		b.WriteString(string(h))
	}
	return b.String()
}

func shownChat(conv string, msgs []working.Message) []byte {
	if len(msgs) == 0 {
		return clearedChat(conv)
	}
	return patchElements("#chat-log:not(:has(#conv-"+conv+"))", "inner", chatLog(conv, msgs))
}

func (s *Server) SetTranscript(fn func() []working.Message) { s.transcript = fn }

func (s *Server) messages() []working.Message {
	if s.transcript == nil {
		return nil
	}
	return s.transcript()
}

func (s *Server) transcriptHTML(n int) []template.HTML { return transcriptCards(s.messages(), n) }

func openCalls(msgs []working.Message) (at int, open map[string]bool) {
	done := map[string]bool{}
	open = map[string]bool{}
	for at = len(msgs) - 1; at >= 0 && msgs[at].Role == "tool"; at-- {
		done[msgs[at].ToolCallID] = true
	}
	if at < 0 || msgs[at].Role != "assistant" {
		return -1, open
	}
	for _, tc := range msgs[at].ToolCalls {
		if !done[tc.ID] {
			open[tc.ID] = true
		}
	}
	return at, open
}

func transcriptCards(msgs []working.Message, n int) []template.HTML {
	start := len(msgs)
	for users := 0; start > 0 && users < n; {
		start--
		if msgs[start].Role == "user" && msgs[start].Kind == "" {
			users++
		}
	}
	results := map[string]working.Message{}
	called := map[string]bool{}
	for _, m := range msgs[start:] {
		switch m.Role {
		case "tool":
			if m.ToolCallID != "" {
				results[m.ToolCallID] = m
			}
		case "assistant":
			for _, tc := range m.ToolCalls {
				called[tc.ID] = true
			}
		}
	}
	var out []template.HTML
	var run []toolCardData
	runs := 0
	put := func(h string) { out = append(out, template.HTML(h)) }
	flush := func() {
		if len(run) > 0 {
			runs++
			put(toolRunOf("h-run-"+strconv.Itoa(runs), run))
			run = nil
		}
	}
	add := func(h string) { flush(); put(h) }
	card := func(d toolCardData) {
		if h, ok := componentCard(d); ok {
			add(h)
		} else if d.done {
			run = append(run, d)
		}
	}
	summarized := false
	last, open := openCalls(msgs)
	for i, m := range msgs[start:] {
		switch {
		case m.Kind != "":
			if !summarized {
				summarized = true
				add(sysRow("Earlier messages were summarized to save room."))
			}
		case m.Role == "user":
			add(sentBubble(m))
		case m.Role == "assistant":
			if text := m.Content + m.JudgeNote(); strings.TrimSpace(text) != "" {
				add(answerBubble(text, ""))
			}
			for _, tc := range m.ToolCalls {
				if start+i == last && open[tc.ID] {
					continue
				}
				r, ok := results[tc.ID]
				card(toolCardData{id: tc.ID, name: tc.Name, args: string(tc.Arguments), done: ok, result: r.Content, isErr: r.ToolError})
			}
		case m.Role == "tool" && !called[m.ToolCallID]:
			card(toolCardData{id: m.ToolCallID, name: "tool", result: m.Content, done: true, isErr: m.ToolError})
		}
	}
	flush()
	return out
}

func sentBubble(m working.Message) string {
	if text, ok := agent.MidTask(m); ok {
		return markedBubble(text, addedMidTask)
	}
	return userBubble(m.Content, uicomp.Via(m.Meta))
}

func (s *Server) handleEventsSSE(w http.ResponseWriter, r *http.Request) {
	setSSEHeaders(w)
	flush(w)
	ctx, act := event.Start(r.Context(), Stream, "stream", "events", "remote", r.RemoteAddr)
	defer act.End(nil)
	ch, unsub := s.broker.Subscribe()
	defer unsub()
	onlyApprovals := r.URL.Query().Get("only") == "approvals"
	cs := newChatStream()
	var opening [][]byte
	if !onlyApprovals {
		opening = s.openChat(cs, ch, r.Header.Get("Last-Event-ID"))
	}
	if !s.patchApprovals(ctx, w) {
		return
	}
	resync := time.NewTicker(queueResync)
	defer resync.Stop()
	lagged := false
	tick := time.NewTicker(thinkingEvery)
	defer tick.Stop()
	stream := time.NewTicker(streamEvery)
	defer stream.Stop()
	if onlyApprovals {
		stream.Stop()
	} else if !writeAll(w, opening) {
		return
	}
	for {
		select {
		case <-r.Context().Done():
			return
		case <-resync.C:
			if !s.patchApprovals(ctx, w) {
				return
			}
		case <-tick.C:
			if !cs.think.IsZero() && !writeAll(w, [][]byte{patchElements("", "", thinkingRow(time.Since(cs.think)))}) {
				return
			}
		case <-stream.C:
			if !writeAll(w, s.chatTick(cs, ch)) {
				return
			}
		case ev, ok := <-ch:
			if !ok {
				return
			}
			behind(ctx, ch, "events", r.RemoteAddr, &lagged)
			if !s.approvalEvent(ctx, w, ev) {
				return
			}
			if onlyApprovals {
				continue
			}
			if !writeAll(w, s.chatEvent(cs, ch, ev)) {
				return
			}
		}
	}
}

func writeAll(w http.ResponseWriter, patches [][]byte) bool {
	for _, p := range patches {
		if _, err := w.Write(p); err != nil {
			return false
		}
	}
	if len(patches) > 0 {
		flush(w)
	}
	return true
}

func (s *Server) approvalEvent(ctx context.Context, w http.ResponseWriter, ev agent.Event) bool {
	if ev.Kind != agent.EventApprovalPending && ev.Kind != agent.EventApprovalResolved {
		return true
	}
	if ev.Kind == agent.EventApprovalPending {
		if _, err := w.Write(patchElements("", "", `<div id="approval-note"></div>`)); err != nil {
			return false
		}
	}
	return s.patchApprovals(ctx, w)
}

var streamEvery = 100 * time.Millisecond

const (
	railCap       = 200
	chatExchanges = 20
	addedMidTask  = "added mid-task"
)

type chatStream struct {
	cur     strings.Builder
	open    bool
	dirty   bool
	n       int
	pending map[string][]string
	tag     string
	turn    int
	sent    map[string]bool
	rail    int
	run     *toolRun
	runs    int
	conv    string
	think   time.Time

	stale   bool
	shown   bool
	lost    bool
	unseen  bool
	turns   map[string]bool
	backlog int
	settled map[string]bool
	redrawn map[string]bool
	answer  string
	folded  []string

	carry, drew uint64

	wait      []string
	waitDrawn int64
	waitSent  bool

	told    bool
	busy    bool
	ctxSent bool
	ctx     agent.ContextReport
}

func newChatStream() *chatStream {
	return &chatStream{tag: strings.ToLower(rand.Text()[:8]), sent: map[string]bool{}, turns: map[string]bool{}}
}

func (cs *chatStream) reset() {
	cs.cur.Reset()
	cs.open, cs.dirty, cs.run, cs.think = false, false, nil, time.Time{}
	cs.settled, cs.redrawn, cs.answer, cs.unseen = nil, nil, "", false
	cs.folded, cs.carry, cs.drew = nil, 0, 0
}

func (cs *chatStream) log() string { return "#chat-log:has(#conv-" + cs.conv + ")" }

func chatMark(conv string, msgs []working.Message) string {
	if len(msgs) == 0 {
		return conv + ".0"
	}
	return conv + "." + strconv.Itoa(len(msgs)) + "." + strconv.FormatInt(msgs[len(msgs)-1].Timestamp.UnixNano(), 36)
}

func (s *Server) openChat(cs *chatStream, ch <-chan agent.Event, seen string) [][]byte {
	cs.reset()
	if cs.lost {
		clear(cs.turns)
	}
	cs.conv, cs.stale, cs.lost = s.conversation(), false, false
	if s.transcript == nil {
		if cs.conv == "" {
			return nil
		}
		return [][]byte{clearedChat(cs.conv)}
	}
	var msgs []working.Message
	for n := -1; n != len(ch); {
		n = len(ch)
		msgs = s.messages()
		cs.backlog = n
	}
	if seen != "" && seen == chatMark(cs.conv, msgs) {
		cs.backlog = 0
		return [][]byte{patchElements("#chat-cur", "remove", ""), patchElements("#chat-thinking", "remove", "")}
	}
	log := chatLog(cs.conv, msgs)
	var last time.Time
	if len(msgs) > 0 {
		last = msgs[len(msgs)-1].Timestamp
	}
	id, q, meta := s.coord.asked(last)
	cs.carry = id
	if q != "" {
		log += userBubble(q, uicomp.Via(meta))
		cs.drew = id
	}
	cs.folded = foldedLast(msgs)
	out := [][]byte{patchElements("#chat-log", "inner", log)}
	cs.settled = map[string]bool{}
	for _, m := range msgs {
		if m.Role == "tool" {
			cs.settled[m.ToolCallID] = true
		}
	}
	at, open := openCalls(msgs)
	cs.redrawn = open
	for i := 0; at >= 0 && i < len(msgs[at].ToolCalls); i++ {
		if tc := msgs[at].ToolCalls[i]; open[tc.ID] {
			delete(cs.settled, tc.ID)
			out = append(out, cs.patches(agent.Event{Kind: agent.EventToolCall, Tool: tc.Name, ToolCallID: tc.ID, Args: string(tc.Arguments)})...)
		}
	}
	if n := len(msgs); n > 0 && msgs[n-1].Role == "assistant" && len(msgs[n-1].ToolCalls) == 0 {
		cs.answer = msgs[n-1].Content + msgs[n-1].JudgeNote()
	}
	return out
}

func foldedLast(msgs []working.Message) (texts []string) {
	for i := len(msgs) - 1; i >= 0; i-- {
		text, ok := agent.MidTask(msgs[i])
		if !ok {
			break
		}
		texts = append(texts, text)
	}
	return texts
}

func (cs *chatStream) sync(conv string, queued int, msgs func() []working.Message) [][]byte {
	if conv == cs.conv {
		return nil
	}
	cs.reset()
	cs.conv, cs.stale, cs.backlog = conv, true, queued
	now := msgs()
	cs.shown = len(now) > 0
	return [][]byte{shownChat(conv, now)}
}

func (s *Server) waitSync(cs *chatStream) [][]byte {
	drawn, now := s.coord.waitDrawn.Load(), s.coord.waiting()
	if cs.waitSent && cs.waitDrawn == drawn && slices.Equal(cs.wait, now) {
		return nil
	}
	cs.waitSent, cs.waitDrawn, cs.wait = true, drawn, now
	return [][]byte{patchElements("", "", waitRows(now))}
}

func (s *Server) carrySync(cs *chatStream, ch <-chan agent.Event) [][]byte {
	id, q := s.coord.carriedTask()
	if id == 0 || id == cs.carry || len(ch) > 0 {
		return nil
	}
	cs.carry, cs.drew = id, id
	q, _ = agent.ParseRoutePrefix(q)
	return [][]byte{append([]byte("id: \n"), patchElements(cs.log(), "append", userBubble(q, ""))...)}
}

func (s *Server) chatTick(cs *chatStream, ch <-chan agent.Event) [][]byte {
	out := append(cs.sync(s.conversation(), len(ch), s.messages), s.waitSync(cs)...)
	out = append(out, s.carrySync(cs, ch)...)
	out = append(out, cs.busyPatch(s.turnRunning())...)
	out = append(out, s.ctxSync(cs)...)
	if cs.lost && len(ch) == 0 {
		return append(out, s.openChat(cs, ch, "")...)
	}
	if p := cs.flush(); p != nil {
		out = append(out, p)
	}
	return out
}

func (cs *chatStream) skip(ev agent.Event) bool {
	queued := cs.backlog > 0
	if queued {
		cs.backlog--
	}
	if ev.Agent != "" {
		return false
	}
	if cs.stale {
		if ev.Kind == agent.EventTurnStart {
			cs.lost = cs.lost || queued && cs.shown
			cs.stale, cs.backlog = false, 0
			return false
		}
		return queued || ev.Kind != agent.EventError && ev.Kind != chatCommandDone
	}
	if ev.Kind == agent.EventInterject {
		i := slices.Index(cs.folded, ev.Text)
		if i >= 0 {
			cs.folded = slices.Delete(cs.folded, i, i+1)
		}
		return queued || i >= 0
	}
	if !queued {
		cs.folded = nil
	}
	switch ev.Kind {
	case agent.EventTurnStart, agent.EventThinking, agent.EventToken, agent.EventFinal, agent.EventTruncated, agent.EventStuck:
		return queued
	case agent.EventToolCall:
		return cs.redrawn[ev.ToolCallID] || queued && cs.settled[ev.ToolCallID]
	case agent.EventToolResult:
		delete(cs.redrawn, ev.ToolCallID)
		return queued && cs.settled[ev.ToolCallID]
	}
	return false
}

func (s *Server) chatEvent(cs *chatStream, ch <-chan agent.Event, ev agent.Event) [][]byte {
	out := cs.sync(s.conversation(), len(ch)+1, s.messages)
	cs.lost = cs.lost || len(ch) >= cap(ch)-1
	started, ended := ev.Agent == "" && ev.Kind == agent.EventTurnStart, ev.Agent == "" && ev.Kind == agent.EventTurnEnd
	whole, carried := false, false
	switch {
	case started:
		_, q, _ := s.coord.asked(time.Time{})
		q, _ = agent.ParseRoutePrefix(q)
		cs.turns[ev.TraceID], cs.unseen = true, cs.unseen || q != ev.Text
		if id, _ := s.coord.carriedTask(); id != 0 && q == ev.Text {
			carried = cs.drew != id
			cs.carry, cs.drew = id, id
		}
	case ended:
		whole = !cs.lost && !cs.unseen && cs.turns[ev.TraceID] && len(cs.turns) == 1
		delete(cs.turns, ev.TraceID)
	}
	id := ""
	if cs.skip(ev) {
		out, whole = append(out, cs.railPatches(ev)...), false
	} else {
		if ended && (cs.lost || len(cs.redrawn) > 0) {
			out = append(out, s.openChat(cs, ch, "")...)
		}
		if carried {
			out = append(out, patchElements(cs.log(), "append", userBubble(ev.Text, "")))
		}
		out = append(out, cs.live(ev)...)
	}
	if whole {
		id = chatMark(cs.conv, s.messages())
	}
	if last := len(out) - 1; last >= 0 && (started || id != "" && len(ch) == 0) {
		out[last] = append([]byte("id: "+id+"\n"), out[last]...)
	}
	return out
}

func (cs *chatStream) live(ev agent.Event) [][]byte {
	if ev.Agent == "" {
		switch ev.Kind {
		case agent.EventTurnStart, agent.EventToken, agent.EventToolCall:
			cs.answer = ""
		case agent.EventFinal, agent.EventTruncated, agent.EventStuck:
			ev.Text = strings.TrimPrefix(ev.Text, cs.answer)
			cs.answer = ""
		}
	}
	out := append(cs.thinking(ev), cs.railPatches(ev)...)
	if ev.Agent == "" && ev.Kind == agent.EventInterject {
		out = append(out, cs.settle()...)
	}
	return append(out, cs.patches(ev)...)
}

func (cs *chatStream) thinking(ev agent.Event) [][]byte {
	if ev.Agent != "" {
		return nil
	}
	started := !cs.think.IsZero()
	switch {
	case ev.Kind == agent.EventThinking:
		cs.think = time.Now()
		if !started {
			return [][]byte{patchElements(cs.log(), "append", thinkingRow(0))}
		}
	case (ev.Kind == agent.EventThought || ev.Kind == agent.EventTurnEnd) && started:
		cs.think = time.Time{}
		return [][]byte{patchElements("#chat-thinking", "remove", "")}
	}
	return nil
}

func (cs *chatStream) cardID(id string) string {
	return cs.tag + "-" + strconv.Itoa(cs.turn) + "-" + id
}

func (cs *chatStream) patches(ev agent.Event) [][]byte { return cs.chatPatches(ev) }

func (cs *chatStream) railPatches(ev agent.Event) [][]byte {
	text, kind := railLine(ev)
	if text == "" {
		return nil
	}
	cs.rail++
	line := `<div class="line k-` + kind + `" id="ar-` + strconv.Itoa(cs.rail) + `"><time>` + time.Now().Format("15:04:05") + `</time>` + html.EscapeString(visibleText(text)) + `</div>`
	out := [][]byte{patchElements("#activity-rail", "append", line)}
	if cs.rail > railCap {
		out = append(out, patchElements("#ar-"+strconv.Itoa(cs.rail-railCap), "remove", ""))
	}
	return out
}

func railTool(ev agent.Event) string {
	if ev.Host == "" {
		return ev.Tool
	}
	return ev.Tool + "@" + ev.Host
}

func railLine(ev agent.Event) (string, string) {
	switch ev.Kind {
	case agent.EventTurnStart:
		return "▸ " + snippetStr(ev.Text, 60), "turn"
	case agent.EventToolCall:
		return "⚡ " + railTool(ev) + "(" + snippetStr(ev.Args, 48) + ")", "tool"
	case agent.EventToolResult:
		if ev.IsErr {
			return "✗ " + railTool(ev) + " · " + ev.Duration.Round(tenth).String() + " · " + snippetStr(ev.Result, 60), "err"
		}
		return "✓ " + railTool(ev) + " · " + ev.Duration.Round(tenth).String(), "ok"
	case agent.EventValidation:
		return "✗ " + ev.Tool + ": " + snippetStr(ev.Text, 60), "err"
	case agent.EventRetry:
		return "↻ " + ev.Tool + " " + snippetStr(ev.Text, 60), "sys"
	case agent.EventInterject:
		return "↪ folding in your message: " + snippetStr(ev.Text, 60), "sys"
	case agent.EventJudge:
		if ev.IsErr {
			return "⚖ judge " + snippetStr(ev.Text, 80), "err"
		}
		return "⚖ judge " + snippetStr(ev.Text, 80), "sys"
	case agent.EventCompact:
		return "⟲ compacted " + snippetStr(ev.Text, 60), "sys"
	case agent.EventIngest, agent.EventBus:
		return "⇄ " + snippetStr(ev.Text, 80), "sys"
	case agent.EventError:
		return "✗ " + snippetStr(ev.Text, 80), "err"
	case agent.EventTruncated:
		return "⏹ step limit reached; answering with what it has", "sys"
	case agent.EventStuck:
		return "⏹ repeating itself; answering with what it has", "sys"
	case agent.EventTurnEnd:
		if ev.IsErr {
			return "✗ answer failed: " + snippetStr(ev.Text, 60), "err"
		}
		return "■ done · " + ev.Duration.Round(tenth).String(), "turn"
	}
	return "", ""
}

func (cs *chatStream) chatPatches(ev agent.Event) [][]byte {
	if ev.Agent != "" || ev.Kind == agent.EventBus {
		return nil
	}
	switch ev.Kind {
	case agent.EventTurnStart:
		cs.turn++
		cs.sent = map[string]bool{}
		cs.run = nil
		return nil
	case agent.EventToken:
		cs.cur.WriteString(ev.Text)
		if !cs.open {
			cs.open = true
			cs.run = nil
			return [][]byte{patchElements(cs.log(), "append", streamingBubble(cs.cur.String()))}
		}
		cs.dirty = true
		return nil
	case agent.EventFinal, agent.EventTruncated, agent.EventStuck:
		cs.run = nil
		text := ev.Text
		if strings.TrimSpace(text) == "" {
			text = cs.cur.String()
		}
		cs.cur.Reset()
		cs.dirty = false
		if strings.TrimSpace(text) == "" {
			if cs.open {
				cs.open = false
				return [][]byte{patchElements("#chat-cur", "remove", "")}
			}
			return nil
		}
		if cs.open {
			cs.open = false
			return [][]byte{patchElements("#chat-cur", "replace", answerBubble(text, ""))}
		}
		return [][]byte{patchElements(cs.log(), "append", answerBubble(text, ""))}
	case agent.EventToolCall:
		id := ev.ToolCallID
		if id == "" {
			cs.n++
			id = fmt.Sprintf("n%d", cs.n)
			if cs.pending == nil {
				cs.pending = map[string][]string{}
			}
			cs.pending[ev.Tool] = append(cs.pending[ev.Tool], id)
		}
		out := cs.settle()
		cid := cs.cardID(id)
		cs.sent[cid] = true
		d := toolCardData{id: cid, call: ev.ToolCallID, name: ev.Tool, args: ev.Args, trace: ev.TraceID}
		if h, ok := componentCard(d); ok {
			cs.run = nil
			return append(out, patchElements(cs.log(), "append", h))
		}
		return append(out, cs.runCard(d)...)
	case agent.EventToolResult:
		return cs.resultPatches(ev)
	}
	var out [][]byte
	if ev.Kind == agent.EventTurnEnd {
		out = cs.settle()
	}
	if b := chatBubble(ev); b != "" {
		if ev.Kind == agent.EventThought && cs.run != nil {
			return [][]byte{patchElements("#"+cs.run.id+"-body", "append", b)}
		}
		cs.run = nil
		return append(out, patchElements(cs.log(), "append", b))
	}
	return out
}

func (cs *chatStream) settle() [][]byte {
	if !cs.open {
		return nil
	}
	text := cs.cur.String()
	cs.cur.Reset()
	cs.open, cs.dirty = false, false
	if strings.TrimSpace(text) == "" {
		return [][]byte{patchElements("#chat-cur", "remove", "")}
	}
	return [][]byte{patchElements("#chat-cur", "replace", answerBubble(text, ""))}
}

func (cs *chatStream) resultPatches(ev agent.Event) [][]byte {
	id := ev.ToolCallID
	if id == "" {
		if ids := cs.pending[ev.Tool]; len(ids) > 0 {
			id, cs.pending[ev.Tool] = ids[0], ids[1:]
		}
	}
	d := toolCardData{call: ev.ToolCallID, name: ev.Tool, args: ev.Args, result: ev.Result, dur: ev.Duration, done: true, isErr: ev.IsErr, trace: ev.TraceID}
	if id != "" {
		d.id = cs.cardID(id)
	}
	if cs.sent[d.id] {
		return append([][]byte{patchElements("", "", toolCard(d))}, cs.runResult(d.id, ev.IsErr)...)
	}
	cs.sent[d.id] = id != ""
	if h, ok := componentCard(d); ok {
		cs.run = nil
		return [][]byte{patchElements(cs.log(), "append", h)}
	}
	return cs.runCard(d)
}

type toolRun struct {
	id        string
	n, failed int
	open      []toolCardData
}

func (r *toolRun) add(d toolCardData) {
	r.n++
	switch {
	case !d.done:
		r.open = append(r.open, d)
	case d.isErr:
		r.failed++
	}
}

func (cs *chatStream) runCard(d toolCardData) [][]byte {
	if cs.run == nil {
		cs.runs++
		cs.run = &toolRun{id: "run-" + cs.tag + "-" + strconv.Itoa(cs.runs)}
		cs.run.add(d)
		return [][]byte{patchElements(cs.log(), "append", cs.run.html(toolCard(d)))}
	}
	r := cs.run
	r.add(d)
	out := [][]byte{patchElements("#"+r.id+"-body", "append", toolCard(d))}
	if r.n == 2 {
		return append(out, patchElements("", "", r.fold()))
	}
	return append(out, patchElements("", "", r.summary()))
}

func (cs *chatStream) runResult(cid string, failed bool) [][]byte {
	r := cs.run
	if r == nil {
		return nil
	}
	i := slices.IndexFunc(r.open, func(d toolCardData) bool { return d.id == cid })
	if i < 0 {
		return nil
	}
	r.open = slices.Delete(r.open, i, i+1)
	if failed {
		r.failed++
	}
	if r.n < 2 {
		return nil
	}
	return [][]byte{patchElements("", "", r.summary())}
}

func (r *toolRun) summary() string {
	label, pills := "Ran "+strconv.Itoa(r.n)+" tools", ""
	if k := len(r.open); k > 0 {
		label = strconv.Itoa(r.n) + " tools"
		pills = ` <span class="pill run">` + html.EscapeString(r.open[k-1].name) + ` running…</span>`
	}
	if r.failed > 0 {
		pills += ` <span class="pill err">` + strconv.Itoa(r.failed) + ` failed</span>`
	}
	return `<summary id="` + r.id + `-sum">` + label + pills + `</summary>`
}

func (r *toolRun) fold() string {
	class := "toolrun-fold"
	if r.n < 2 {
		class += " one"
	}
	return `<details class="` + class + `" id="` + r.id + `-fold">` + r.summary() + `</details>`
}

func (r *toolRun) html(cards string) string {
	return `<div class="toolrun" id="` + r.id + `">` + r.fold() + `<div class="toolrun-body" id="` + r.id + `-body">` + cards + `</div></div>`
}

func toolRunOf(id string, cards []toolCardData) string {
	r := &toolRun{id: id, n: len(cards)}
	var b strings.Builder
	for _, d := range cards {
		if d.isErr {
			r.failed++
		}
		b.WriteString(toolCard(d))
	}
	return r.html(b.String())
}

func (cs *chatStream) flush() []byte {
	if !cs.open || !cs.dirty {
		return nil
	}
	cs.dirty = false
	return patchElements("", "", streamingBubble(cs.cur.String()))
}

func behind(ctx context.Context, ch <-chan agent.Event, stream, remote string, reported *bool) {
	if !*reported && len(ch) >= cap(ch)-1 {
		*reported = true
		StreamLagging.Log(ctx, "stream", stream, "remote", remote)
	}
}

func chatText(r *http.Request) string {
	if strings.Contains(r.Header.Get("Content-Type"), "json") {
		var sig struct {
			Text string `json:"text"`
		}
		if json.NewDecoder(r.Body).Decode(&sig) == nil && strings.TrimSpace(sig.Text) != "" {
			return strings.TrimSpace(sig.Text)
		}
	}
	return strings.TrimSpace(r.FormValue("text"))
}

type chatInput struct {
	text      string
	component string
	choice    int
	fields    map[string]string
}

func readChatInput(r *http.Request) chatInput {
	in := chatInput{choice: -1, fields: map[string]string{}}
	if strings.Contains(r.Header.Get("Content-Type"), "json") {
		var sig map[string]any
		if json.NewDecoder(r.Body).Decode(&sig) == nil {
			in.text, _ = sig["text"].(string)
			in.component, _ = sig["component"].(string)
			switch v := sig["choice"].(type) {
			case float64:
				in.choice = int(v)
			case string:
				if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil {
					in.choice = n
				}
			}
			for k, v := range sig {
				if strings.HasPrefix(k, "f_") {
					in.fields[k] = fmt.Sprint(v)
				}
			}
		}
	} else {
		in.text = r.FormValue("text")
		in.component = r.FormValue("component")
		if n, err := strconv.Atoi(strings.TrimSpace(r.FormValue("choice"))); err == nil {
			in.choice = n
		}
		for k, v := range r.PostForm {
			if strings.HasPrefix(k, "f_") && len(v) > 0 {
				in.fields[k] = v[0]
			}
		}
	}
	in.text, in.component = strings.TrimSpace(in.text), strings.TrimSpace(in.component)
	return in
}

func (s *Server) componentAnswer(in chatInput) (string, map[string]any, error) {
	gone := errors.New("That form is gone: your agent no longer has it (a restart, or an older conversation was tidied away). Ask again.")
	if s.transcript == nil {
		return "", nil, gone
	}
	for _, m := range s.transcript() {
		if m.Role != "assistant" {
			continue
		}
		for _, tc := range m.ToolCalls {
			if tc.ID != in.component || tc.Name != uicomp.ToolName {
				continue
			}
			c, _, err := uicomp.Parse(tc.Arguments)
			if err != nil {
				return "", nil, errors.New("That component can't be used: " + err.Error())
			}
			fields := map[string]string{}
			if c.Form != nil {
				for _, fl := range c.Form.Fields {
					if v, ok := in.fields[uicomp.FieldSignal(tc.ID, fl.Name)]; ok {
						fields[fl.Name] = v
					}
				}
			}
			text, err := uicomp.Fill(c, uicomp.Inputs{Choice: in.choice, Fields: fields})
			if err != nil {
				return "", nil, err
			}
			if chatCommandLine(text) {
				return "", nil, errors.New(c.Kind + ": the message must not start with /; a component never sends a command")
			}
			return text, uicomp.Meta(c, tc.ID), nil
		}
	}
	return "", nil, gone
}

const clearChatBox = "event: datastar-patch-signals\ndata: signals {\"text\":\"\"}\n\n"

func (s *Server) handleChatSend(w http.ResponseWriter, r *http.Request) {
	in := readChatInput(r)
	text, via := in.text, ""
	var meta map[string]any
	if in.component != "" {
		t, m, err := s.componentAnswer(in)
		if err != nil {
			setSSEHeaders(w)
			_, _ = w.Write(patchElements("#chat-log", "append",
				`<div class="msg sys"><div class="dim">`+html.EscapeString(err.Error())+`</div></div>`))
			s.writeStatusPatch(w)
			flush(w)
			return
		}
		text, meta, via = t, m, uicomp.Via(m)
	}
	if text == "" {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	setSSEHeaders(w)
	if in.component == "" && chatCommandLine(text) {
		s.chatCommand(w, r, text)
		flush(w)
		return
	}
	res := s.coord.send(text, meta, s.validCookie(r), in.component == "")
	switch res {
	case sendStarted:
		_, _ = w.Write(patchElements("#chat-log", "append", userBubble(text, via)))
		_, _ = w.Write([]byte(clearChatBox))
	case sendAdded:
		_, _ = w.Write(patchElements("", "", waitRows(s.coord.waiting())))
		if s.chat.Held != nil && s.chat.Held() > 0 {
			_, _ = w.Write(patchElements("#chat-log", "append", sysRow(chatImagesHeld)))
		}
		_, _ = w.Write([]byte(clearChatBox))
	case sendRepeat:
		_, _ = w.Write([]byte(clearChatBox))
	default:
		if res == sendNotOperator {
			refused(r, "chat message added without a signed-in browser", r.Pattern)
		}
		_, _ = w.Write(patchElements("#chat-log", "append", sysRow(notSent(res))))
	}
	s.writeStatusPatch(w)
	flush(w)
	if res == sendAdded {
		s.coord.waitDrawn.Add(1)
	}
}

func notSent(res sendResult) string {
	switch res {
	case sendOff:
		return "Chat isn't available on this Tenant."
	case sendNotOperator:
		return "Not sent: only a signed-in browser can add a message to the task that is running. Your message is still in the box — send it again when it's done."
	case sendFull:
		return "Not sent: " + strconv.Itoa(agent.InboxCap) + " messages are already waiting for this task. Your message is still in the box — send it again in a moment, or press Stop."
	case sendStopping:
		return "Not sent: your agent is still stopping. Your message is still in the box — send it again in a moment."
	}
	return "Not sent: your agent is still answering. Send it again when it's done, or press Stop."
}

func (s *Server) writeStatusPatch(w http.ResponseWriter) {
	if part, err := s.uiPart("ui-status", s.statusView()); err == nil {
		_, _ = w.Write(patchElements("", "", part))
	}
}

func (s *Server) handleChatInterject(w http.ResponseWriter, r *http.Request) {
	t := chatText(r)
	if chatCommandLine(t) {
		http.Error(w, wsNoCommands, http.StatusConflict)
		return
	}
	if t == "" {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	res := s.coord.interject(t, s.validCookie(r))
	if res == sendAdded {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if res == sendNotOperator {
		refused(r, "chat message added without a signed-in browser", r.Pattern)
	}
	http.Error(w, res.reason(), http.StatusConflict)
}

func (s *Server) handleChatStop(w http.ResponseWriter, _ *http.Request) {
	s.coord.stopActive()
	s.job.stop()
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) clearChat() string {
	c, ok := s.agent.(conversationClearer)
	busy, _ := s.coord.busy()
	switch {
	case !ok:
		return "This Tenant's conversation can't be cleared from here. In the terminal app, use /clear."
	case busy:
		return "Not cleared: your agent is still answering. Try again when it's done, or press Stop."
	case !c.ClearIdle():
		return "Not cleared: your agent is still answering. Try again when it's done."
	}
	if s.chat.Drop != nil {
		s.chat.Drop()
	}
	return ""
}

func (s *Server) handleChatClear(w http.ResponseWriter, r *http.Request) {
	msg, errMsg := "", s.clearChat()
	if errMsg == "" {
		msg = "Started a new conversation."
	}
	s.formDone(w, r, "/chat", msg, errMsg, func() (string, error) { return part(s.tmpl.chat, "chat-new", s.clearNote()) })
	if errMsg == "" && r.Header.Get("Datastar-Request") != "" {
		writeAll(w, [][]byte{shownChat(s.conversation(), s.messages())})
	}
}

func chatBubble(ev agent.Event) string {
	if ev.Agent != "" || ev.Kind == agent.EventBus {
		return ""
	}
	switch string(ev.Kind) {
	case "final", "truncated", "stuck":
		if strings.TrimSpace(ev.Text) == "" {
			return ""
		}
		return answerBubble(ev.Text, "")
	case "tool_call":
		return toolCard(toolCardData{id: ev.ToolCallID, name: ev.Tool, args: ev.Args, trace: ev.TraceID})
	case "tool_result":
		return toolCard(toolCardData{id: ev.ToolCallID, name: ev.Tool, args: ev.Args, result: ev.Result, dur: ev.Duration, done: true, isErr: ev.IsErr, trace: ev.TraceID})
	case "thought":
		t := "thought for " + ev.Duration.Round(tenth).String()
		if ev.IsErr {
			t += " (the call failed)"
		}
		return sysRow(t)
	case "turn_end":
		if ev.Think == 0 && ev.Tools == 0 {
			return ""
		}
		return sysRow("turn " + ev.Duration.Round(tenth).String() + " — thinking " + ev.Think.Round(tenth).String() + " · tools " + ev.Tools.Round(tenth).String())
	case "interject":
		return markedBubble(ev.Text, addedMidTask)
	case "error":
		return errorRow(ev.Text)
	case "command":
		return cmdRow(ev.Text)
	case "notice":
		return sysRow(snippetStr(ev.Text, 200))
	}
	return ""
}

func errorRow(text string) string {
	for _, why := range []string{notReadStopped, notReadSignedOut} {
		if unread, ok := strings.CutPrefix(text, why); ok {
			return sysRow("⚠ "+strings.TrimSpace(why)) + markedBubble(unread, "not sent")
		}
	}
	return sysRow("⚠ " + snippetStr(text, 200))
}

func sysRow(text string) string {
	return `<div class="msg sys"><div class="dim">` + html.EscapeString(text) + `</div></div>`
}

func userBubble(text, via string) string {
	if via != "" {
		via = "via " + via
	}
	return markedBubble(text, via)
}

func markedBubble(text, mark string) string {
	b := `<div class="msg user"><div class="bubble">` + html.EscapeString(visibleText(text)) + `</div>`
	if mark != "" {
		b += `<div class="via dim">` + html.EscapeString(mark) + `</div>`
	}
	return b + `</div>`
}

const waitDrawnBytes = 2000

func waitRows(texts []string) string {
	var b strings.Builder
	b.WriteString(`<div id="chat-wait" class="chat-wait" aria-live="polite">`)
	for _, t := range texts {
		b.WriteString(markedBubble(capText(t, waitDrawnBytes), "waiting"))
	}
	b.WriteString(`</div>`)
	return b.String()
}

func answerBubble(text, id string) string {
	idAttr := ""
	if id != "" {
		idAttr = ` id="` + html.EscapeString(id) + `"`
	}
	return `<div class="msg a"` + idAttr + `><div class="av">t</div><div class="bubble md">` + string(md.HTML(visibleText(text))) + `</div></div>`
}

func streamingBubble(text string) string {
	return `<div class="msg a" id="chat-cur"><div class="av">t</div><div class="bubble">` + html.EscapeString(visibleText(text)) + `</div></div>`
}

type toolCardData struct {
	id, call, name, args, result, trace string
	dur                                 time.Duration
	done, isErr                         bool
}

func toolCard(d toolCardData) string {
	if h, ok := componentCard(d); ok {
		return h
	}
	var b strings.Builder
	b.WriteString(`<details class="tool`)
	if !d.done {
		b.WriteString(` running`)
	}
	b.WriteString(`"`)
	if d.id != "" {
		b.WriteString(` id="tool-` + html.EscapeString(d.id) + `"`)
	}
	if d.isErr {
		b.WriteString(" open")
	}
	b.WriteString(`><summary>⚡ ` + html.EscapeString(d.name))
	if a := snippetStr(d.args, 80); a != "" {
		b.WriteString(` <span class="dim">` + html.EscapeString(a) + `</span>`)
	}
	took := ""
	if d.dur > 0 {
		took = " " + d.dur.Round(tenth).String()
	}
	switch {
	case !d.done:
		b.WriteString(` <span class="pill run">running…</span>`)
	case d.isErr:
		b.WriteString(` <span class="pill err">error` + took + `</span>`)
	default:
		b.WriteString(` <span class="pill ok">ok` + took + `</span>`)
	}
	b.WriteString(`</summary><div class="tool-body">`)
	if a := strings.TrimSpace(d.args); a != "" {
		b.WriteString(`<div class="lbl">asked</div><pre class="tool-io">` + html.EscapeString(visibleText(capText(a, 2000))) + `</pre>`)
	}
	if d.done {
		label := "got"
		if d.isErr {
			label = "error"
		}
		b.WriteString(`<div class="lbl">` + label + `</div><pre class="tool-io">` + html.EscapeString(visibleText(capText(d.result, 4000))) + `</pre>`)
	}
	if d.trace != "" {
		b.WriteString(`<a class="dim" href="` + html.EscapeString(logsHref(filterTerm("trace", d.trace))) + `">open in Logs</a>`)
	}
	b.WriteString(`</div></details>`)
	return b.String()
}

func componentCard(d toolCardData) (string, bool) {
	if d.name != uicomp.ToolName || d.isErr {
		return "", false
	}
	c, _, err := uicomp.Parse([]byte(d.args))
	if err != nil {
		return "", false
	}
	var b strings.Builder
	b.WriteString(`<div class="msg comp-wrap"`)
	if d.id != "" {
		b.WriteString(` id="tool-` + html.EscapeString(d.id) + `"`)
	}
	b.WriteString(`>` + uicomp.HTML(c, cmp.Or(d.call, d.id), visibleText) + `</div>`)
	return b.String(), true
}

func capText(s string, n int) string {
	if len(s) <= n {
		return s
	}
	cut := n
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + "…"
}

var thinkingEvery = time.Second

const tenth = 100 * time.Millisecond

func thinkingRow(d time.Duration) string {
	t := "thinking…"
	if d >= time.Second {
		t += " " + shortDur(d)
	}
	return `<div class="msg sys" id="chat-thinking"><div class="dim">` + t + `</div></div>`
}

func snippetStr(s string, n int) string {
	s = strings.Join(strings.Fields(visibleText(s)), " ")
	if len(s) <= n {
		return s
	}
	cut := n
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + "…"
}
