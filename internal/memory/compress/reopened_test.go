package compress

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"tenant/internal/memory/archive"
	"tenant/internal/memory/working"
	"tenant/internal/model"
	"tenant/internal/model/testllm"
)

type onlyModel struct{ *testllm.Fake }

func (m onlyModel) LLMForRole(context.Context, model.Role) (model.LLM, model.Profile, error) {
	return m.Fake, model.Profile{}, nil
}

func TestReopened_IsWhatACompactionKeeps(t *testing.T) {
	summary := strings.Repeat("a fact worth keeping. ", 130)
	for name, c := range map[string]struct {
		exchanges, results, resultBytes, answerBytes int
		summarized                                   bool
	}{
		"short exchanges":           {60, 1, 100, 1500, true},
		"long results":              {30, 4, 16000, 400, true},
		"long answers":              {12, 0, 0, 30000, true},
		"one task with many steps":  {1, 200, 5000, 400, false},
		"two tasks with many steps": {2, 60, 9000, 3000, true},
	} {
		t.Run(name, func(t *testing.T) {
			var msgs []working.Message
			var sizes []archive.Replayed
			add := func(m working.Message) {
				msgs = append(msgs, m)
				sizes = append(sizes, archive.Replayed{Role: m.Role, Bytes: len(m.Role) + len(m.Content)})
			}
			for i := range c.exchanges {
				add(working.Message{Role: "user", Content: fmt.Sprintf("question %d", i)})
				for j := range c.results {
					id := fmt.Sprintf("call_1a2b3c4d_%d", 1000*i+j)
					add(working.Message{Role: "assistant", ToolCalls: []model.ToolCall{{ID: id, Name: "read"}}})
					add(working.Message{Role: "tool", ToolCallID: id, Content: id + strings.Repeat("x", c.resultBytes)})
				}
				add(working.Message{Role: "assistant", Content: strings.Repeat("y", c.answerBytes)})
			}
			fake := testllm.New()
			fake.GenerateFn = func(context.Context, model.GenerateRequest) (*model.GenerateResponse, error) {
				return &model.GenerateResponse{Text: summary}, nil
			}
			comp := &Compressor{Router: onlyModel{fake}}
			small, _, err := comp.Microcompact(msgs)
			if err != nil {
				t.Fatal(err)
			}
			out, changed, err := comp.Compact(context.Background(), small)
			if err != nil || changed != c.summarized {
				t.Fatalf("compacted %v, %v", changed, err)
			}
			kept := 0
			for _, m := range out {
				kept += len(m.Role) + len(m.Content)
			}
			if got := Reopened(sizes); got < kept*9/10 || got > kept*11/10 {
				t.Errorf("estimated %d bytes, a compaction leaves %d", got, kept)
			}
		})
	}
}
