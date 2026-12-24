package runtrace

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"sync"
	"time"
)

type Run struct {
	TraceID          string     `json:"trace_id"`
	ParentTraceID    string     `json:"parent_trace_id,omitempty"`
	AgentID          string     `json:"agent_id,omitempty"`
	SessionID        string     `json:"session_id,omitempty"`
	Source           string     `json:"source"`
	StartedAt        time.Time  `json:"started_at"`
	CompletedAt      *time.Time `json:"completed_at,omitempty"`
	Model            string     `json:"model,omitempty"`
	Provider         string     `json:"provider,omitempty"`
	LatencyMS        int64      `json:"latency_ms"`
	ThinkMS          int64      `json:"think_ms"`
	ToolsMS          int64      `json:"tools_ms"`
	PromptTokens     int        `json:"prompt_tokens"`
	CompletionTokens int        `json:"completion_tokens"`
	CostEstimateUSD  *float64   `json:"cost_estimate_usd,omitempty"`
	Retries          int        `json:"retries"`
	Fallbacks        []Fallback `json:"fallbacks"`
	ToolCalls        []ToolCall `json:"tool_calls"`
	Approvals        []Approval `json:"approvals"`
	Outcome          string     `json:"outcome"`
	ErrorClass       string     `json:"error_class,omitempty"`
	Verdict          *Verdict   `json:"verdict,omitempty"`
}

type Verdict struct {
	Task    bool      `json:"task"`
	Done    bool      `json:"done"`
	Summary string    `json:"summary,omitempty"`
	By      string    `json:"by,omitempty"`
	At      time.Time `json:"at"`
}

type Fallback struct {
	From   string `json:"from"`
	To     string `json:"to"`
	Reason string `json:"reason,omitempty"`
}

type ToolCall struct {
	ID        string `json:"id,omitempty"`
	Name      string `json:"name"`
	Host      string `json:"host,omitempty"`
	Arguments string `json:"arguments,omitempty"`
	Result    string `json:"result,omitempty"`
	Outcome   string `json:"outcome"`
	Via       string `json:"via,omitempty"`
	TookMS    int64  `json:"took_ms,omitempty"`
}

type Approval struct {
	ID       string `json:"id"`
	RunID    string `json:"run_id"`
	Category string `json:"category,omitempty"`
	Action   string `json:"action"`
	Detail   string `json:"detail,omitempty"`
	Note     string `json:"note,omitempty"`
	Origin   string `json:"origin,omitempty"`
	Outcome  string `json:"outcome"`
	Via      string `json:"via,omitempty"`
}

func NewID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return hex.EncodeToString([]byte(time.Now().UTC().Format(time.RFC3339Nano)))
	}
	return hex.EncodeToString(b[:])
}

type spanKey struct{}

type Span struct {
	mu                  sync.Mutex
	traceID             string
	model, provider     string
	prompt, completion  int
	retries             int
	thinkTime, toolTime time.Duration
	fallbacks           []Fallback
	tools               []ToolCall
	approvals           []Approval
	verdict             *Verdict
}

func NewSpan(traceID string) *Span { return &Span{traceID: traceID} }

func (s *Span) SetVerdict(v Verdict) {
	if s == nil {
		return
	}
	if v.At.IsZero() {
		v.At = time.Now().UTC()
	}
	s.mu.Lock()
	s.verdict = &v
	s.mu.Unlock()
}

func WithSpan(ctx context.Context, span *Span) context.Context {
	return context.WithValue(ctx, spanKey{}, span)
}

func SpanFromContext(ctx context.Context) *Span {
	if ctx == nil {
		return nil
	}
	span, _ := ctx.Value(spanKey{}).(*Span)
	return span
}

func IDFromContext(ctx context.Context) string { return SpanFromContext(ctx).TraceID() }

func (s *Span) TraceID() string {
	if s == nil {
		return ""
	}
	return s.traceID
}

func (s *Span) SetModel(model, provider string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.model, s.provider = model, provider
	s.mu.Unlock()
}

func (s *Span) AddUsage(prompt, completion int) {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.prompt += prompt
	s.completion += completion
	s.mu.Unlock()
}

func (s *Span) AddRetry() {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.retries++
	s.mu.Unlock()
}

func (s *Span) AddThink(d time.Duration) {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.thinkTime += d
	s.mu.Unlock()
}

func (s *Span) AddToolTime(d time.Duration) {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.toolTime += d
	s.mu.Unlock()
}

func (s *Span) Phases() (think, tools time.Duration) {
	if s == nil {
		return 0, 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.thinkTime, s.toolTime
}

func (s *Span) AddFallback(from, to, reason string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.fallbacks = append(s.fallbacks, Fallback{From: from, To: to, Reason: reason})
	s.mu.Unlock()
}

func (s *Span) AddTool(call ToolCall) {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.tools = append(s.tools, call)
	s.mu.Unlock()
}

func (s *Span) AddApproval(a Approval) {
	if s == nil {
		return
	}
	a.RunID = s.traceID
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.approvals {
		if s.approvals[i].ID == a.ID {
			s.approvals[i] = a
			return
		}
	}
	s.approvals = append(s.approvals, a)
}

func (s *Span) Apply(r *Run) {
	if s == nil || r == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	r.Model, r.Provider = s.model, s.provider
	r.PromptTokens, r.CompletionTokens = s.prompt, s.completion
	r.Retries = s.retries
	r.ThinkMS, r.ToolsMS = s.thinkTime.Milliseconds(), s.toolTime.Milliseconds()
	r.Fallbacks = append([]Fallback(nil), s.fallbacks...)
	r.ToolCalls = append([]ToolCall(nil), s.tools...)
	r.Approvals = append([]Approval(nil), s.approvals...)
	if s.verdict != nil {
		v := *s.verdict
		r.Verdict = &v
	}
}
