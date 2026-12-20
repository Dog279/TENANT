package main

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"

	"tenant/internal/eval"
	"tenant/internal/model"
)

const tlBusyRecord = "S3"

type tlRecords struct {
	mu      sync.Mutex
	records map[string]string
	refused map[string]bool
}

func newTLRecords(t *eval.Task) *tlRecords {
	if t == nil || t.Subset != eval.SubsetToolLoop || len(t.Expected.FinalState) == 0 {
		return nil
	}
	return &tlRecords{records: map[string]string{}, refused: map[string]bool{}}
}

func (r *tlRecords) over(base evalToolSurface) evalToolSurface {
	if r == nil {
		return base
	}
	return newEvalOverlay(base, r)
}

func (r *tlRecords) Tools() []model.ToolSpec {
	return []model.ToolSpec{
		{Name: "fixture_record_create", Description: "Creates one record in the fixture's record store: an id and a line of text. An id that is already taken is refused.",
			Parameters: json.RawMessage(`{"type":"object","properties":{"id":{"type":"string","description":"the record's id"},"text":{"type":"string","description":"the record's text"}},"required":["id","text"]}`)},
		{Name: "fixture_record_list", Description: "Lists the fixture's records, one a line: id, then text.",
			Parameters: json.RawMessage(`{"type":"object","properties":{}}`)},
	}
}

func (r *tlRecords) Dispatch(_ context.Context, call model.ToolCall) (string, bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if call.Name == "fixture_record_list" {
		return strings.Join(r.lines(), "\n"), false, nil
	}
	var in struct{ ID, Text string }
	if err := json.Unmarshal(call.Arguments, &in); err != nil || in.ID == "" || in.Text == "" {
		return "fixture_record_create needs an id and a text", true, nil
	}
	switch _, taken := r.records[in.ID]; {
	case taken:
		return fmt.Sprintf("record %s already exists", in.ID), true, nil
	case in.ID == tlBusyRecord && !r.refused[in.ID]:
		r.refused[in.ID] = true
		return fmt.Sprintf("the record store was busy and did not create %s; nothing was written, try again", in.ID), true, nil
	}
	r.records[in.ID] = in.Text
	return "created " + in.ID, false, nil
}

func (r *tlRecords) lines() []string {
	out := make([]string, 0, len(r.records))
	for id, text := range r.records {
		out = append(out, id+" "+text)
	}
	slices.Sort(out)
	return out
}

func (r *tlRecords) FinalState() []string {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.lines()
}
