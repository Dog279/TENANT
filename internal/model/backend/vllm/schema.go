package vllm

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"tenant/internal/model"
)

type responseFormat struct {
	Type       string      `json:"type"`
	JSONSchema *schemaSpec `json:"json_schema,omitempty"`
}

type schemaSpec struct {
	Name   string          `json:"name"`
	Schema json.RawMessage `json:"schema"`
}

const schemaName = "reply"

func (b *Backend) applySchema(body *chatRequest, schema json.RawMessage) bool {
	if len(schema) == 0 || !b.profile.SupportsGrammar || b.schemaRefused.Load() {
		return false
	}
	body.ResponseFormat = &responseFormat{Type: "json_schema", JSONSchema: &schemaSpec{Name: schemaName, Schema: schema}}
	return true
}

func (b *Backend) postChat(ctx context.Context, body *chatRequest, schema json.RawMessage, out *chatResponse) error {
	sent := b.applySchema(body, schema)
	status, err := b.postJSONStatus(ctx, b.chatPath(), body, out)
	if err == nil || !sent || !fieldRefused(status, err) {
		return err
	}
	body.ResponseFormat = nil
	if bareErr := b.postJSON(ctx, b.chatPath(), body, out); bareErr != nil {
		if errors.Is(bareErr, model.ErrInvalidRequest) || errors.Is(bareErr, model.ErrContextOverflow) {
			return err
		}
		return bareErr
	}
	if b.schemaRefused.CompareAndSwap(false, true) {
		model.SchemaNotSent.Log(ctx, "profile", b.profile.ID, "model", b.profile.Model, "endpoint", b.profile.Endpoint, "err", err)
	}
	return nil
}

func fieldRefused(status int, err error) bool {
	return (status == http.StatusBadRequest || status == http.StatusUnprocessableEntity) && !errors.Is(err, model.ErrContextOverflow)
}
