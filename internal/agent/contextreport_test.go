package agent_test

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"tenant/internal/agent"
	"tenant/internal/memory/compress"
	"tenant/internal/memory/episodic"
	"tenant/internal/memory/semantic"
	"tenant/internal/memory/working"
	"tenant/internal/model"
)

var summarizedAt = time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

func toMarkedSummary(context.Context, []working.Message) ([]working.Message, bool, error) {
	return []working.Message{{Role: "user", Content: "the summary", Kind: compress.KindCompactionSummary, Timestamp: summarizedAt}}, true, nil
}

func answerWithUsage(u model.Usage) func(context.Context, model.GenerateRequest) (*model.GenerateResponse, error) {
	return func(context.Context, model.GenerateRequest) (*model.GenerateResponse, error) {
		return &model.GenerateResponse{Text: "done", FinishReason: "stop", Usage: u}, nil
	}
}

func reportTurn(t *testing.T, a *agent.Agent) *agent.TurnResult {
	t.Helper()
	res, err := a.Turn(context.Background(), agent.TurnRequest{UserQuery: "how full is the window?"})
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func partsOf(r agent.ContextReport) int {
	return r.Conversation + r.Tools + r.System + r.Soul + r.Skills + r.Facts + r.Episodes
}

func withRecalled(t *testing.T) func(*agent.Config) {
	return func(cfg *agent.Config) {
		t.Helper()
		facts, err := semantic.Open(filepath.Join(t.TempDir(), "facts.db"))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = facts.Close() })
		p, err := cfg.Router.ForRole(model.RoleEmbedder)
		if err != nil {
			t.Fatal(err)
		}
		vec := []float32{1, 0, 0, 0, 0, 0, 0, 0}
		if _, err := facts.Insert(context.Background(), &semantic.Fact{
			AgentID: cfg.AgentID, Fact: "the build runs on Linux", Confidence: 1, EmbedderID: p.ID, Embedding: vec,
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := cfg.Episodic.Insert(context.Background(), &episodic.Episode{
			AgentID: cfg.AgentID, Prompt: "an earlier question", Response: "an earlier answer", EmbedderID: p.ID, Embedding: vec,
		}); err != nil {
			t.Fatal(err)
		}
		cfg.Semantic = facts
		cfg.SystemPrompt = "Answer briefly and name what you did."
	}
}

func TestContextReport_BeforeAnyRequest(t *testing.T) {
	a, _, _, _ := buildAgentFull(t, model.Profile{}, nil, dispatchOK("unused"), nil, nil)
	if got := a.ContextReport(); got != (agent.ContextReport{}) {
		t.Errorf("before any request: %+v", got)
	}
	a.ClearContext()
	if got := a.ContextReport(); got != (agent.ContextReport{}) {
		t.Errorf("cleared before any request: %+v", got)
	}
}

func TestContextReport_TotalIsWhatTheServerCounted(t *testing.T) {
	var window, reply int
	tools := []model.ToolSpec{{Name: "lookup", Description: "Looks a thing up."}}
	a, fake, _, _ := buildAgentFull(t, model.Profile{}, tools, dispatchOK("ok"), nil, nil, withRecalled(t), func(cfg *agent.Config) {
		p, err := cfg.Router.ForRole(model.RolePlanner)
		if err != nil {
			t.Fatal(err)
		}
		window, reply = p.ContextLength, p.ReserveResponse
	})
	fake.GenerateFn = answerWithUsage(model.Usage{PromptTokens: 54321, CompletionTokens: 7})
	reportTurn(t, a)
	r := a.ContextReport()
	if !r.Known || !r.Exact || r.Used != 54321 {
		t.Errorf("known %v, exact %v, used %d, want the server's 54321", r.Known, r.Exact, r.Used)
	}
	if got := partsOf(r); got != 54321 {
		t.Errorf("the parts add up to %d: %+v", got, r)
	}
	if r.Conversation <= 0 || r.Tools <= 0 || r.System <= 0 || r.Facts <= 0 || r.Episodes <= 0 {
		t.Errorf("a part that is in the prompt has no tokens: %+v", r)
	}
	if window == 0 || r.Limit != window || r.Reply != reply || r.Free != max(0, r.Limit-r.Used-r.Reply) {
		t.Errorf("limit %d (window %d), reply %d (reserve %d), free %d", r.Limit, window, r.Reply, reply, r.Free)
	}
}

func TestContextReport_AboutUntilTheServerAnswers(t *testing.T) {
	a, fake, _, _ := buildAgentFull(t, model.Profile{}, nil, dispatchOK("unused"), nil, nil)
	var during agent.ContextReport
	usage := model.Usage{PromptTokens: 4321}
	fake.GenerateFn = func(ctx context.Context, req model.GenerateRequest) (*model.GenerateResponse, error) {
		during = a.ContextReport()
		return answerWithUsage(usage)(ctx, req)
	}
	for range 2 {
		res := reportTurn(t, a)
		if want := res.Reports[0].Total; !during.Known || during.Exact || during.Used != want {
			t.Errorf("while the server reads the prompt: %+v, want about %d", during, want)
		}
		if r := a.ContextReport(); !r.Exact || r.Used != 4321 || r.Free <= 0 || r.Free != r.Limit-4321-r.Reply {
			t.Errorf("after the answer: %+v", r)
		}
	}
	usage = model.Usage{}
	res := reportTurn(t, a)
	if r := a.ContextReport(); !r.Known || r.Exact || r.Used != res.Reports[0].Total {
		t.Errorf("a server that counts nothing: %+v, want about %d", r, res.Reports[0].Total)
	}
}

func TestContextReport_ASummedCountIsNotExact(t *testing.T) {
	var counted []int
	a, fake, _, _ := buildAgentFull(t, model.Profile{}, nil, dispatchOK("unused"), nil, nil, func(cfg *agent.Config) {
		cfg.Observer = func(e agent.Event) {
			if e.Kind == agent.EventUsage {
				counted = append(counted, e.PromptTokens)
			}
		}
	})
	fake.GenerateFn = answerWithUsage(model.Usage{PromptTokens: 900000, Summed: true})
	res := reportTurn(t, a)
	if r := a.ContextReport(); !r.Known || r.Exact || r.Used != res.Reports[0].Total {
		t.Errorf("a count of several requests: %+v, want about %d", r, res.Reports[0].Total)
	}
	if len(counted) != 1 || counted[0] != 900000 {
		t.Errorf("usage events: %v, want the server's 900000", counted)
	}
}

func TestContextReport_DropsAfterAClear(t *testing.T) {
	a, fake, w, _ := buildAgentFull(t, model.Profile{}, nil, dispatchOK("unused"), nil, nil, withRecalled(t))
	w.Append(working.Message{Role: "user", Content: strings.Repeat("old text ", 500), Kind: compress.KindCompactionSummary, Timestamp: summarizedAt})
	fake.GenerateFn = answerWithUsage(model.Usage{PromptTokens: 54321})
	reportTurn(t, a)
	was := a.ContextReport()
	if was.Conversation == 0 || was.Facts == 0 || was.Episodes == 0 || !was.Compacted.Equal(summarizedAt) {
		t.Fatalf("before the clear: %+v", was)
	}
	if _, cleared := a.ClearContext(); !cleared {
		t.Fatal("not cleared")
	}
	r := a.ContextReport()
	if !r.Known || r.Exact || r.Conversation != 0 || r.Facts != 0 || r.Episodes != 0 || !r.Compacted.IsZero() {
		t.Errorf("after the clear: %+v", r)
	}
	if r.System == 0 || r.Used >= was.Used || r.Used != partsOf(r) {
		t.Errorf("after the clear: used %d (was %d), parts %d, system %d", r.Used, was.Used, partsOf(r), r.System)
	}
}

func TestContextReport_DropsAfterACompaction(t *testing.T) {
	for _, automatic := range []bool{false, true} {
		a, fake, w, _ := buildAgentFull(t, model.Profile{}, nil, dispatchOK("unused"), nil, nil,
			withRecalled(t), withCompactor(compactorFunc(toMarkedSummary)))
		fake.GenerateFn = answerWithUsage(model.Usage{PromptTokens: 54321})
		slot := reportTurn(t, a).Reports[0].WorkingSlot
		fill := slot / 2
		if automatic {
			fill = slot * 3 / 4
		}
		w.Append(working.Message{Role: "user", Content: strings.Repeat("x", 4*fill)})
		fake.GenerateFn = answerWithUsage(model.Usage{PromptTokens: slot + 54321})
		reportTurn(t, a)
		if !automatic {
			if r := a.ContextReport(); !r.Exact || r.Conversation < fill || !r.Compacted.IsZero() {
				t.Fatalf("before the compaction: %+v", r)
			}
			if _, _, _, busy, err := a.CompactNow(context.Background()); busy || err != nil {
				t.Fatalf("busy %v, err %v", busy, err)
			}
		}
		r := a.ContextReport()
		if want := len("user"+"the summary") / 4; r.Exact || r.Conversation != want || !r.Compacted.Equal(summarizedAt) {
			t.Errorf("automatic %v: %+v, want a conversation of %d", automatic, r, want)
		}
		if r.Used >= fill || r.Facts == 0 || r.Episodes == 0 {
			t.Errorf("automatic %v: used %d of a prompt over %d, facts %d, episodes %d", automatic, r.Used, fill, r.Facts, r.Episodes)
		}
	}
}

func TestContextReport_SkillsHaveTheirOwnRow(t *testing.T) {
	read := func(skills agent.SkillRetriever) (agent.ContextReport, *agent.TurnResult) {
		a, fake, _, _ := buildAgentFull(t, model.Profile{}, nil, dispatchOK("unused"), nil, nil, func(cfg *agent.Config) {
			if skills != nil {
				cfg.Skills = skills
			}
		})
		fake.GenerateFn = answerWithUsage(model.Usage{})
		res := reportTurn(t, a)
		return a.ContextReport(), res
	}
	without, _ := read(nil)
	with, res := read(fakeSkills{{Name: "short-one", Description: "A short skill.", Recipe: "Do the short thing."}})
	if without.Skills != 0 || with.Skills == 0 || with.Skills != res.SkillsTokens {
		t.Errorf("skills: %d without, %d with, the task counted %d", without.Skills, with.Skills, res.SkillsTokens)
	}
	if got := with.System + with.Skills; got != res.Reports[0].SystemTokens {
		t.Errorf("system %d and skills %d are %d, want %d", with.System, with.Skills, got, res.Reports[0].SystemTokens)
	}
	if d := with.System - without.System; d < -1 || d > 1 {
		t.Errorf("the system row moved from %d to %d with a skill", without.System, with.System)
	}
}

func TestContextReport_CompactionPoint(t *testing.T) {
	a, fake, w, _ := buildAgentFull(t, model.Profile{}, nil, dispatchOK("unused"), nil, nil, withCompactor(noopCompactor{}))
	fake.GenerateFn = answerWithUsage(model.Usage{})
	budget := reportTurn(t, a).Reports[0]
	at := int(0.70 * float64(budget.WorkingSlot))
	r := a.ContextReport()
	if at <= 0 || r.CompactAt != at || r.CompactLeft != at-r.Conversation {
		t.Errorf("about: compacts at %d, %d left, want %d and %d", r.CompactAt, r.CompactLeft, at, at-r.Conversation)
	}

	fake.GenerateFn = answerWithUsage(model.Usage{PromptTokens: 54321})
	budget = reportTurn(t, a).Reports[0]
	scaled := int(int64(int(0.70*float64(budget.WorkingSlot))) * 54321 / int64(budget.Total))
	r = a.ContextReport()
	if !r.Exact || r.CompactAt != scaled || r.CompactLeft != scaled-r.Conversation {
		t.Errorf("exact: %+v, want it to compact at %d", r, scaled)
	}

	w.Append(working.Message{Role: "user", Content: strings.Repeat("x", 4*budget.WorkingSlot*9/10)})
	reportTurn(t, a)
	if r = a.ContextReport(); r.Conversation <= r.CompactAt || r.CompactLeft != 0 {
		t.Errorf("past the point: %+v", r)
	}

	b, fake, _, _ := buildAgentFull(t, model.Profile{}, nil, dispatchOK("unused"), nil, nil)
	fake.GenerateFn = answerWithUsage(model.Usage{PromptTokens: 54321})
	reportTurn(t, b)
	if r := b.ContextReport(); r.CompactAt != 0 || r.CompactLeft != 0 {
		t.Errorf("no compactor: compacts at %d, %d left", r.CompactAt, r.CompactLeft)
	}
}

type shrinksThenFails struct{}

func (shrinksThenFails) Microcompact([]working.Message) ([]working.Message, bool, error) {
	return []working.Message{{Role: "user", Content: "shortened"}}, true, nil
}

func (shrinksThenFails) Compact(_ context.Context, msgs []working.Message) ([]working.Message, bool, error) {
	return msgs, false, errors.New("no summary")
}

func TestContextReport_DropsWhenOnlyOldResultsWereShortened(t *testing.T) {
	a, fake, w, _ := buildAgentFull(t, model.Profile{}, nil, dispatchOK("unused"), nil, nil, withCompactor(shrinksThenFails{}))
	fake.GenerateFn = answerWithUsage(model.Usage{PromptTokens: 54321})
	slot := reportTurn(t, a).Reports[0].WorkingSlot
	w.Append(working.Message{Role: "user", Content: strings.Repeat("x", 3*slot)})
	reportTurn(t, a)
	if r, want := a.ContextReport(), len("user"+"shortened")/4; r.Exact || r.Conversation != want || !r.Compacted.IsZero() {
		t.Errorf("%+v, want a conversation of %d", r, want)
	}
}

func TestContextReport_ALateCountIsNotPutOnAnotherRequest(t *testing.T) {
	a, fake, _, _ := buildAgentFull(t, model.Profile{}, nil, dispatchOK("unused"), nil, nil)
	firstAsked, secondAsked := make(chan struct{}), make(chan struct{})
	releaseFirst, releaseSecond := make(chan struct{}), make(chan struct{})
	var calls atomic.Int32
	fake.GenerateFn = func(ctx context.Context, req model.GenerateRequest) (*model.GenerateResponse, error) {
		if calls.Add(1) == 1 {
			close(firstAsked)
			<-releaseFirst
			return answerWithUsage(model.Usage{PromptTokens: 54321})(ctx, req)
		}
		close(secondAsked)
		<-releaseSecond
		return answerWithUsage(model.Usage{PromptTokens: 4321})(ctx, req)
	}
	run := func() <-chan error {
		ended := make(chan error, 1)
		go func() {
			_, err := a.Turn(context.Background(), agent.TurnRequest{UserQuery: "how full is the window?"})
			ended <- err
		}()
		return ended
	}
	first := run()
	<-firstAsked
	second := run()
	<-secondAsked
	was := a.ContextReport()
	close(releaseFirst)
	if err := <-first; err != nil {
		t.Fatal(err)
	}
	if r := a.ContextReport(); r.Exact || r != was {
		t.Errorf("the first task's count was put on the second one's request: %+v, was %+v", r, was)
	}
	close(releaseSecond)
	if err := <-second; err != nil {
		t.Fatal(err)
	}
	if r := a.ContextReport(); !r.Exact || r.Used != 4321 {
		t.Errorf("after the second answer: %+v", r)
	}
}
