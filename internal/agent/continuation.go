package agent

import (
	"context"
	"slices"

	"tenant/internal/memory/archive"
	"tenant/internal/memory/assemble"
	"tenant/internal/memory/compress"
	"tenant/internal/memory/working"
	"tenant/internal/model"
)

type fixedPart struct {
	profile string
	tools   int
	tokens  int
}

func (a *Agent) ResultBytes() int {
	profile, _ := a.Router().ForRole(a.plannerRole)
	return profile.ToolResultCap() * toolResultCharsPerToken
}

func (a *Agent) Continuation(ctx context.Context) func(archive.SessionInfo) int {
	profile, _ := a.Router().ForRole(a.plannerRole)
	fixed, point := a.fixedTokens(ctx, profile), 0
	if a.cfg.Compactor != nil {
		point = assemble.CompactionPoint(profile)
	}
	open, held := a.SessionID(), a.cfg.Working.Messages()
	return func(s archive.SessionInfo) int {
		r := s.Replay
		counted := r.Prompt > 0
		switch {
		case s.ID == open && (!counted || rewritten(held)):
			return fixed + estimateRouteContext(held, "")
		case s.ID != open && point > 0 && tokensIn(r.Bytes) >= point:
			return fixed + tokensIn(compress.Reopened(r.Newest))
		case counted:
			return r.Prompt + tokensIn(r.Since)
		}
		return fixed + tokensIn(r.Bytes)
	}
}

func tokensIn(bytes int) int { return (bytes + toolResultCharsPerToken - 1) / toolResultCharsPerToken }

func rewritten(msgs []working.Message) bool {
	return slices.ContainsFunc(msgs, func(m working.Message) bool { return m.Kind != "" })
}

func (a *Agent) promptOnRecord(u model.Usage) int {
	if u.Summed || u.PromptTokens <= 0 || u.PromptTokens > archive.MaxPromptTokens || rewritten(a.cfg.Working.Messages()) {
		return 0
	}
	return u.PromptTokens
}

func (a *Agent) fixedTokens(ctx context.Context, profile model.Profile) int {
	if f := a.fixed.Load(); f != nil && f.profile == profile.ID && f.tools == len(a.cfg.Tools.All()) {
		return f.tokens
	}
	lazy, tools := a.lazyOn(profile), a.cfg.Tools.All()
	if core, ok := a.cfg.Tools.(CoreToolLister); ok && lazy {
		tools = core.CoreTools()
	}
	tools, _ = filterGatedTools(tools, profile)
	tools = model.MinifyToolSchemas(tools)
	if lazy = a.reachOn(lazy, tools, profile); lazy {
		tools = a.buildLazyTools(tools, nil, profile)
	}
	bytesOver4 := assemble.CounterFunc(func(_ context.Context, text string) (int, error) { return tokensIn(len(text)), nil })
	built, err := assemble.New(bytesOver4).Assemble(ctx, assemble.Request{
		Profile: profile, Soul: a.soul(), SystemPrompt: a.stablePrompt(lazy, profile), UserProfile: a.cfg.UserProfile.Render(),
		ProjectSME: a.projectSME(), Tools: a.scriptStubs(tools, profile), AgentID: a.cfg.AgentID,
	})
	if err != nil {
		return 0
	}
	return built.BudgetReport.Total + tokensIn(a.skillBytes(ctx, profile)+assemble.MemorySample(ctx, a.cfg.Semantic, a.cfg.Episodic, a.cfg.AgentID))
}

func (a *Agent) skillBytes(ctx context.Context, profile model.Profile) int {
	if a.cfg.Skills == nil {
		return 0
	}
	cards, err := a.cfg.Skills.RetrieveSkills(ctx, nil, 3)
	if err != nil || len(cards) == 0 {
		return 0
	}
	read, ok := a.cfg.Tools.Get(SkillReadTool)
	section, _ := renderSkills(cards, ok && !profile.SkillsInline && (read.Gate == "" || profile.AllowsTool(read.Gate)))
	return len(section)
}
