package main

import (
	"context"
	"encoding/json"
	"strings"

	"tenant/internal/memory/semantic"
	"tenant/internal/model"
)

type memoryTool struct {
	sem        *semantic.Store
	emb        model.Embedder
	embedderID string
	agentID    string
	note       func(fact string)
}

func (memoryTool) Tools() []model.ToolSpec {
	params := json.RawMessage(`{"type":"object","properties":{` +
		`"fact":{"type":"string","description":"one durable, self-contained sentence to remember about the user, their preferences, or their work"}` +
		`},"required":["fact"]}`)
	return []model.ToolSpec{{
		Name: "memory_remember",
		Description: "Persist a durable fact to long-term memory when the user asks you to remember something, " +
			"or states a lasting preference or fact about themselves or their work. Write ONE atomic, self-contained " +
			"sentence (it must make sense without the surrounding conversation). Do NOT use this for transient or " +
			"conversational details. This writes to factual memory only — it cannot change your identity/persona.",
		Parameters: params,
	}}
}

func (t memoryTool) Dispatch(ctx context.Context, call model.ToolCall) (string, bool, error) {
	var a struct {
		Fact string `json:"fact"`
	}
	if err := json.Unmarshal(call.Arguments, &a); err != nil {
		return "invalid arguments: " + err.Error(), true, nil
	}
	fact := strings.TrimSpace(a.Fact)
	if fact == "" {
		return "fact is required", true, nil
	}
	if t.sem == nil || t.emb == nil || t.embedderID == "" {
		return "memory is unavailable in this session (no embedder configured)", true, nil
	}
	vecs, err := t.emb.Embed(ctx, []string{fact})
	if err != nil || len(vecs) != 1 || len(vecs[0]) == 0 {
		return "could not save to memory: the embedder is unavailable, so this fact can't be made retrievable. Try again once embeddings are back.", true, nil
	}
	id, err := t.sem.Insert(ctx, &semantic.Fact{
		AgentID:    t.agentID,
		Visibility: semantic.VisibilityPrivate,
		Fact:       fact,
		Confidence: 0.95,
		EmbedderID: t.embedderID,
		Embedding:  vecs[0],
		OriginJob:  "remember",
	})
	if err != nil {
		return "memory write failed: " + err.Error(), true, nil
	}
	_ = id
	if t.note != nil {
		t.note(fact)
	}
	return "remembered: " + fact, false, nil
}
