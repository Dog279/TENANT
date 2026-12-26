package main

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"tenant/internal/agent"
	"tenant/internal/memory/skills"
	"tenant/internal/model"
)

func TestTeamHelperReadsTheOrchestratorsSkills(t *testing.T) {
	ctx := context.Background()
	st := memSkills(t)
	for name, trust := range map[string]string{"source-reconciliation": skills.TrustTrusted, "unreviewed": skills.TrustUntrusted} {
		if _, err := st.UpsertWithSource(ctx, &skills.Skill{
			AgentID: "main", Name: name, Description: "when two sources disagree", Recipe: "1. Compare the keys.",
			Status: skills.StatusLive, Enabled: true, Trust: trust,
		}, skills.OriginOperator); err != nil {
			t.Fatal(err)
		}
	}
	c := &commonFlags{backend: "echo", agent: "main", dataDir: t.TempDir(), cfgDir: t.TempDir()}
	stores, closeStores, err := openStores(c)
	if err != nil {
		t.Fatal(err)
	}
	defer closeStores()
	rt := newTeamRuntime(TeamConfig{OrchID: "main", Skills: st, Stores: stores})
	helper, closeTools := rt.agentTools("main-programmer-1")
	defer closeTools()
	call := func(tool, args string) (string, bool) {
		out, isErr, err := helper.Dispatch(ctx, model.ToolCall{Name: tool, Arguments: json.RawMessage(args)})
		if err != nil {
			t.Fatal(err)
		}
		return out, isErr
	}

	if out, isErr := call(agent.SkillReadTool, `{"name":"source-reconciliation"}`); isErr || !strings.Contains(out, "Compare the keys") {
		t.Fatalf("a helper could not read its orchestrator's trusted skill: %q", out)
	}
	if out, isErr := call(agent.SkillReadTool, `{"name":"unreviewed"}`); !isErr || !strings.Contains(out, "not trusted") {
		t.Fatalf("a helper read a skill the operator has not trusted: %q", out)
	}
	if out, isErr := call(agent.SkillReadTool, `{"name":"missing"}`); !isErr || !strings.Contains(out, "There is no skill named") {
		t.Fatalf("a skill nobody has: %q", out)
	}
	offered := retrieved(t, rt.skillRetriever("main-programmer-1").(skillRetriever))
	if !slices.Contains(offered, "source-reconciliation") || slices.Contains(offered, "unreviewed") {
		t.Fatalf("skills offered to the helper = %v", offered)
	}

	if out, isErr := call("skill_save", `{"name":"source-reconciliation","description":"mine","recipe":"overwritten"}`); isErr {
		t.Fatalf("skill_save: %q", out)
	}
	kept, err := st.GetByName(ctx, "main", "source-reconciliation")
	if err != nil || kept == nil || kept.Recipe != "1. Compare the keys." || kept.Trust != skills.TrustTrusted {
		t.Fatalf("a helper's save changed its orchestrator's skill: %+v (%v)", kept, err)
	}
	if own, _ := st.GetByName(ctx, "main-programmer-1", "source-reconciliation"); own == nil || own.Trust != skills.TrustUntrusted {
		t.Fatalf("the helper's own save = %+v", own)
	}
}
