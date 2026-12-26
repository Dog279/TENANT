package agent

import (
	"cmp"
	"time"

	"tenant/internal/memory/assemble"
	"tenant/internal/memory/compress"
	"tenant/internal/memory/working"
	"tenant/internal/model"
	"tenant/internal/runtrace"
)

type ContextReport struct {
	Known        bool
	Exact        bool
	Limit        int
	Used         int
	Conversation int
	Tools        int
	System       int
	Soul         int
	Skills       int
	Facts        int
	Episodes     int
	Reply        int
	Free         int
	CompactAt    int
	CompactLeft  int
	Compacted    time.Time
}

type contextSnap struct {
	report    assemble.BudgetReport
	skills    int
	reply     int
	prompt    int
	conv      string
	compacted time.Time
}

func (a *Agent) ContextReport() ContextReport {
	s := a.ctxSnap.Load()
	if s != nil && s.conv != a.ConversationID() {
		a.rebaseContext(false)
		s = a.ctxSnap.Load()
	}
	if s == nil {
		return ContextReport{}
	}
	br, skills := s.report, min(s.skills, s.report.SystemTokens)
	r := ContextReport{
		Known: true, Limit: cmp.Or(br.ContextWindow, br.WritableBudget), Reply: s.reply, Compacted: s.compacted,
		Conversation: br.WorkingTokens + br.UserQueryToks, Tools: br.ToolTokens, System: br.SystemTokens - skills,
		Soul: br.SoulTokens, Skills: skills, Facts: br.FactTokens, Episodes: br.EpisodeTokens,
	}
	if a.cfg.Compactor != nil {
		r.CompactAt = int(compactionHighFrac * float64(br.WorkingSlot))
	}
	r.Used = r.Conversation + r.Tools + r.System + r.Soul + r.Skills + r.Facts + r.Episodes
	if s.prompt > 0 && r.Used > 0 {
		r.fit(s.prompt)
	}
	r.CompactLeft = max(0, r.CompactAt-r.Conversation)
	r.Free = max(0, r.Limit-r.Used-r.Reply)
	return r
}

func (r *ContextReport) fit(total int) {
	est, left := int64(r.Used), total
	for _, p := range []*int{&r.Tools, &r.System, &r.Soul, &r.Skills, &r.Facts, &r.Episodes} {
		*p = int(int64(*p) * int64(total) / est)
		left -= *p
	}
	r.Conversation, r.CompactAt = left, int(int64(r.CompactAt)*int64(total)/est)
	r.Used, r.Exact = total, true
}

func (a *Agent) noteBudget(iter int, br assemble.BudgetReport, skills int, profile model.Profile) *contextSnap {
	s := &contextSnap{
		report: br, skills: skills, reply: profile.ReserveResponse, conv: a.ConversationID(),
		compacted: lastCompaction(a.cfg.Working.Messages()),
	}
	a.ctxSnap.Store(s)
	a.fixed.Store(&fixedPart{profile: profile.ID, tools: len(a.cfg.Tools.All()), tokens: br.Total - br.WorkingTokens - br.UserQueryToks})
	a.emit(Event{Kind: EventMemory, Iter: iter, Budget: &br})
	return s
}

func (a *Agent) noteUsage(sent *contextSnap, span *runtrace.Span, iter int, u model.Usage) {
	if u.PromptTokens <= 0 && u.CompletionTokens <= 0 {
		return
	}
	if u.PromptTokens > 0 && !u.Summed {
		counted := *sent
		counted.prompt = u.PromptTokens
		a.ctxSnap.CompareAndSwap(sent, &counted)
	}
	span.AddUsage(u.PromptTokens, u.CompletionTokens)
	a.emit(Event{Kind: EventUsage, Iter: iter, PromptTokens: u.PromptTokens, CompletionTokens: u.CompletionTokens})
}

func (a *Agent) rebaseContext(recalled bool) {
	old := a.ctxSnap.Load()
	if old == nil {
		return
	}
	msgs := a.cfg.Working.Messages()
	s := *old
	s.prompt, s.conv, s.compacted = 0, a.ConversationID(), lastCompaction(msgs)
	s.report.WorkingTokens = estimateRouteContextBytes(msgs) / toolResultCharsPerToken
	s.report.UserQueryToks = 0
	if !recalled {
		s.report.FactTokens, s.report.EpisodeTokens = 0, 0
	}
	a.ctxSnap.CompareAndSwap(old, &s)
}

func lastCompaction(msgs []working.Message) time.Time {
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Kind == compress.KindCompactionSummary {
			return msgs[i].Timestamp
		}
	}
	return time.Time{}
}
