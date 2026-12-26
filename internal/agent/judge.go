package agent

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"

	"tenant/internal/runtrace"
)

type Judge interface {
	Triage(ctx context.Context, prompt string) (task bool, use JudgeUsage, err error)
	Check(ctx context.Context, ex Exchange) (Verdict, error)
	MaxRounds() int
}

var ErrJudgeOff = errors.New("judge loop is off")

type Exchange struct {
	Request string
	Tools   []ToolCallResult
	Answer  string
}

type Verdict struct {
	Done    bool
	Summary string
	Nudge   string
	Use     JudgeUsage
}

type JudgeUsage struct {
	Model       string
	InputTokens int
}

var judgeCooldown = time.Minute

type judgeTurn struct {
	triage  chan judgeTriage
	task    *bool
	rounds  int
	request strings.Builder
}

type judgeTriage struct {
	task bool
	use  JudgeUsage
	err  error
}

func (a *Agent) startJudge(ctx context.Context, req TurnRequest) *judgeTurn {
	if a.cfg.Judge == nil || req.NoJudge || req.ParentTraceID != "" || strings.TrimSpace(req.UserQuery) == "" {
		return nil
	}
	if req.RouteSurface == RouteSurfacePeer || req.RouteSurface == RouteSurfaceResearch {
		return nil
	}
	if time.Now().UnixNano() < a.judgeRetryAt.Load() {
		return nil
	}
	jt := &judgeTurn{triage: make(chan judgeTriage, 1)}
	jt.request.WriteString(req.UserQuery)
	go func() {
		task, use, err := a.cfg.Judge.Triage(ctx, req.UserQuery)
		jt.triage <- judgeTriage{task, use, err}
	}()
	return jt
}

func (a *Agent) judgeIsTask(ctx context.Context, jt *judgeTurn, iter int, span spanUsage) bool {
	if jt.task != nil {
		return *jt.task
	}
	no := false
	jt.task = &no
	select {
	case t := <-jt.triage:
		a.judgeUsage(iter, span, t.use)
		if t.err != nil {
			a.judgeFailed(ctx, t.err)
			return false
		}
		jt.task = &t.task
		if t.task {
			a.emit(Event{Kind: EventJudge, Iter: iter, Text: "task: checking the answer"})
		}
		return t.task
	case <-ctx.Done():
		select {
		case t := <-jt.triage:
			a.judgeUsage(iter, span, t.use)
		default:
		}
	}
	return false
}

func (a *Agent) judgeFinal(ctx context.Context, jt *judgeTurn, iter int, room bool, tools []ToolCallResult, answer string, at time.Time, span spanUsage) (nudge, note string) {
	if !a.judgeIsTask(ctx, jt, iter, span) {
		return "", ""
	}
	t0 := time.Now()
	v, err := a.cfg.Judge.Check(ctx, Exchange{Request: jt.request.String(), Tools: tools, Answer: answer})
	if err != nil {
		a.judgeFailed(ctx, err)
		return "", ""
	}
	cost := " · " + strconv.Itoa(v.Use.InputTokens) + " tokens, " + strconv.FormatFloat(time.Since(t0).Seconds(), 'f', 1, 64) + "s"
	a.judgeRetryAt.Store(0)
	a.judgeUsage(iter, span, v.Use)
	max := a.cfg.Judge.MaxRounds()
	blocked := hitBoundary(tools)
	switch {
	case v.Done:
		span.SetVerdict(runtrace.Verdict{Task: true, Done: true, Summary: v.Summary, By: v.Use.Model})
		a.emit(Event{Kind: EventJudge, Iter: iter, Text: "done ✓ " + v.Summary + cost})
		return "", ""
	case jt.rounds < max && room && !blocked:
		jt.rounds++
		a.emit(Event{Kind: EventJudge, Iter: iter, Text: "sent back (" + strconv.Itoa(jt.rounds) + "/" + strconv.Itoa(max) + "): " + v.Summary + cost})
		return v.Nudge, ""
	default:
		why := "after " + strconv.Itoa(jt.rounds) + " rounds"
		switch {
		case blocked:
			why = "not sent back: an action was blocked"
		case !room:
			why = "the loop forced this answer"
		}
		span.SetVerdict(runtrace.Verdict{Task: true, Summary: v.Summary, By: v.Use.Model})
		a.emit(Event{Kind: EventJudge, Iter: iter, Text: "not confirmed (" + why + "): " + v.Summary + cost})
		note = "\n\n— judge: not confirmed (" + v.Summary + ")"
		a.cfg.Working.NoteAnswer(answer, at, note)
		return "", note
	}
}

func hitBoundary(tools []ToolCallResult) bool {
	for _, t := range tools {
		if t.Err != nil && strings.HasPrefix(t.Err.Error(), "blocked:") {
			return true
		}
		if t.IsError && strings.HasPrefix(t.Result, "blocked:") {
			return true
		}
	}
	return false
}

func (a *Agent) judgeUsage(iter int, span spanUsage, use JudgeUsage) {
	if use.InputTokens <= 0 {
		return
	}
	span.AddUsage(use.InputTokens, 0)
	a.emit(Event{Kind: EventUsage, Iter: iter, PromptTokens: use.InputTokens})
}

func (a *Agent) judgeFailed(ctx context.Context, err error) {
	if errors.Is(err, ErrJudgeOff) || ctx.Err() != nil {
		return
	}
	if a.judgeRetryAt.Swap(time.Now().Add(judgeCooldown).UnixNano()) == 0 {
		a.emit(Event{Kind: EventJudge, Text: "unavailable, answers go out unchecked: " + err.Error(), IsErr: true})
	}
}

func (a *Agent) judgeForced(ctx context.Context, jt *judgeTurn, iter int, tools []ToolCallResult, answer string, at time.Time, span spanUsage) string {
	if jt == nil {
		return ""
	}
	_, note := a.judgeFinal(ctx, jt, iter, false, tools, answer, at, span)
	return note
}

type spanUsage interface {
	AddUsage(prompt, completion int)
	SetVerdict(v runtrace.Verdict)
}
