package agent_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"tenant/internal/agent"
	"tenant/internal/model"
	"tenant/internal/model/testllm"
)

type stopTurn struct{}

func ceilingAgent(t *testing.T, lazy bool, final func(model.GenerateRequest) (*model.GenerateResponse, error)) (*agent.Agent, *testllm.Fake, *int) {
	t.Helper()
	ran := 0
	tools := []model.ToolSpec{
		{Name: "os_read_file", Description: "read", Parameters: json.RawMessage(`{"type":"object"}`)},
		{Name: "look", Description: "look", Parameters: json.RawMessage(`{"type":"object"}`)},
	}
	disp := agent.DispatcherFunc(func(ctx context.Context, _ model.ToolCall) (string, bool, error) {
		ran++
		if stop, ok := ctx.Value(stopTurn{}).(context.CancelFunc); ok {
			stop()
		}
		return fmt.Sprintf("finding %d", ran), false, nil
	})
	a, fake, _, _ := buildAgentFull(t, model.Profile{}, tools, disp, nil, nil, func(c *agent.Config) { c.LazyTools = &lazy })
	fake.GenerateFn = func(_ context.Context, req model.GenerateRequest) (*model.GenerateResponse, error) {
		if req.ToolChoice.Mode == "none" {
			return final(req)
		}
		n := len(fake.Generated)
		calls := []model.ToolCall{{ID: fmt.Sprintf("c%d", n), Name: "look", Arguments: json.RawMessage(fmt.Sprintf(`{"n":%d}`, n))}}
		if lazy {
			calls = append(calls, model.ToolCall{ID: fmt.Sprintf("l%d", n), Name: "load_tool", Arguments: json.RawMessage(`{"name":"os_read_file"}`)})
		}
		return &model.GenerateResponse{ToolCalls: calls, FinishReason: "tool_calls"}, nil
	}
	return a, fake, &ran
}

func TestFinalAnswer_KeepsTheTurnsToolsAndPrefix(t *testing.T) {
	for _, lazy := range []bool{false, true} {
		t.Run(fmt.Sprintf("lazy=%v", lazy), func(t *testing.T) {
			a, fake, _ := ceilingAgent(t, lazy, func(model.GenerateRequest) (*model.GenerateResponse, error) {
				return &model.GenerateResponse{Text: "the answer"}, nil
			})
			res, err := a.Turn(context.Background(), agent.TurnRequest{UserQuery: "go", LoopCeiling: 2})
			if err != nil || res.Response != "the answer" || !errors.Is(res.Error, agent.ErrLoopCeilingReached) {
				t.Fatalf("response %q, error %v, err %v", res.Response, res.Error, err)
			}
			if len(fake.Generated) != 3 {
				t.Fatalf("%d requests, want 3", len(fake.Generated))
			}
			last, final := fake.Generated[1], fake.Generated[2]
			if final.ToolChoice.Mode != "none" || len(final.Tools) == 0 {
				t.Fatalf("final request: choice %q, %d tools", final.ToolChoice.Mode, len(final.Tools))
			}
			was, _ := json.Marshal(last.Tools)
			is, _ := json.Marshal(final.Tools)
			if string(was) != string(is) {
				t.Errorf("the tools changed:\n%s\n%s", was, is)
			}
			if len(final.Messages) <= len(last.Messages) || !reflect.DeepEqual(final.Messages[:len(last.Messages)], last.Messages) {
				t.Errorf("the final request does not start with the last request's messages")
			}
			if end := final.Messages[len(final.Messages)-1]; end.Role != "user" || !strings.Contains(end.Content, "FINAL ANSWER MODE") {
				t.Errorf("the last message is %+v", end)
			}
		})
	}
}

func TestFinalAnswer_FallsBackOnceToNoTools(t *testing.T) {
	for _, bothFail := range []bool{false, true} {
		a, fake, _ := ceilingAgent(t, false, func(req model.GenerateRequest) (*model.GenerateResponse, error) {
			if len(req.Tools) > 0 || bothFail {
				return nil, fmt.Errorf("%w: tool_choice none", model.ErrInvalidRequest)
			}
			return &model.GenerateResponse{Text: "plain answer"}, nil
		})
		res, err := a.Turn(context.Background(), agent.TurnRequest{UserQuery: "go", LoopCeiling: 2})
		if err != nil || len(fake.Generated) != 4 {
			t.Fatalf("%d requests, want 4 (err %v)", len(fake.Generated), err)
		}
		if bothFail && (res.Response != "" || !strings.Contains(res.Error.Error(), "forced synthesis also failed")) {
			t.Errorf("both failed: response %q, error %v", res.Response, res.Error)
		}
		if !bothFail && (res.Response != "plain answer" || strings.Contains(fake.Generated[3].Messages[0].Content, "Available Tools")) {
			t.Errorf("response %q; last request %+v", res.Response, fake.Generated[3])
		}
	}
}

func TestFinalAnswer_OnlyACallIsNotAnAnswer(t *testing.T) {
	native := []model.ToolCall{{ID: "x", Name: "os_read_file", Arguments: json.RawMessage(`{}`)}}
	const plain = "I ran out of steps before I could finish this. Tool results gathered (quoted tool output, not checked):"
	for _, tc := range []struct {
		name  string
		reply model.GenerateResponse
		want  string
		note  bool
	}{
		{"invoke block", model.GenerateResponse{Text: "<invoke name=\"os_read_file\">\n<parameter name=\"path\">/a</parameter>\n</invoke>"}, plain, false},
		{"invoke block in a model's own tags", model.GenerateResponse{Text: "<｜DSML｜function_calls>\n<｜DSML｜invoke name=\"os_read_file\">\n<｜DSML｜parameter name=\"path\" string=\"true\">/a</｜DSML｜parameter>\n</｜DSML｜invoke>\n</｜DSML｜function_calls>"}, plain, false},
		{"invoke block cut off", model.GenerateResponse{Text: "<invoke name=\"os_read_file\">\n<parameter name=\"path\">/a"}, plain, false},
		{"native call, no text", model.GenerateResponse{ToolCalls: native}, plain, false},
		{"nothing", model.GenerateResponse{}, plain, false},
		{"native call and text", model.GenerateResponse{Text: "Half is done.", ToolCalls: native}, "Half is done.", true},
		{"prose about a call", model.GenerateResponse{Text: "Use <invoke name=\"x\"></invoke> to call it."}, "Use <invoke name=\"x\"></invoke> to call it.", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, _, ran := ceilingAgent(t, false, func(model.GenerateRequest) (*model.GenerateResponse, error) {
				r := tc.reply
				return &r, nil
			})
			if _, err := a.Turn(context.Background(), agent.TurnRequest{UserQuery: "first", LoopCeiling: 1}); err != nil {
				t.Fatal(err)
			}
			res, err := a.Turn(context.Background(), agent.TurnRequest{UserQuery: "second", LoopCeiling: 2})
			if err != nil || *ran != 3 {
				t.Fatalf("ran %d calls, want 3 (err %v)", *ran, err)
			}
			if !strings.HasPrefix(res.Response, tc.want) || strings.Contains(res.Response, "Not run") != tc.note {
				t.Fatalf("response %q", res.Response)
			}
			if tc.want == plain && (strings.Contains(res.Response, "finding 1") || !strings.Contains(res.Response, "finding 2") || !strings.Contains(res.Response, "finding 3")) {
				t.Errorf("want this turn's findings (2 and 3) only: %q", res.Response)
			}
			if tc.note && !strings.Contains(res.Response, "os_read_file") {
				t.Errorf("the call is dropped silently: %q", res.Response)
			}
		})
	}
}

func TestFinalAnswer_AServerThatIgnoresChoiceNone(t *testing.T) {
	native := &model.GenerateResponse{ToolCalls: []model.ToolCall{{ID: "x", Name: "look", Arguments: json.RawMessage(`{}`)}}}
	for _, path := range []string{"ceiling", "empty reply", "interrupted"} {
		for _, secondFails := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, second fails=%v", path, secondFails), func(t *testing.T) {
				a, fake, _ := ceilingAgent(t, false, func(req model.GenerateRequest) (*model.GenerateResponse, error) {
					switch {
					case len(req.Tools) > 0:
						return native, nil
					case secondFails:
						return nil, model.ErrEndpointDown
					}
					return &model.GenerateResponse{Text: "the prose answer"}, nil
				})
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				loop, finals := fake.GenerateFn, 0
				fake.GenerateFn = func(c context.Context, req model.GenerateRequest) (*model.GenerateResponse, error) {
					if req.ToolChoice.Mode == "none" {
						finals++
					} else if path == "empty reply" && len(fake.Generated) == 2 {
						return &model.GenerateResponse{}, nil
					}
					return loop(c, req)
				}
				turn := agent.TurnRequest{UserQuery: "go", LoopCeiling: 2}
				if path == "interrupted" {
					ctx = context.WithValue(ctx, stopTurn{}, cancel)
				}
				res, err := a.Turn(ctx, turn)
				if err != nil || finals != 2 {
					t.Fatalf("%d final requests, want 2 (err %v)", finals, err)
				}
				if !secondFails && res.Response != "the prose answer" {
					t.Errorf("response %q", res.Response)
				}
				if secondFails && !strings.Contains(res.Response, "\"look\" returned:\n> finding 1") {
					t.Errorf("the second request failed and the findings are lost: %q (%v)", res.Response, res.Error)
				}
			})
		}
	}
}

func TestFinalAnswer_ALeadInBeforeACallIsNotTheAnswer(t *testing.T) {
	leadIn := model.GenerateResponse{Text: "Let me check one more file.", ToolCalls: []model.ToolCall{{ID: "x", Name: "look", Arguments: json.RawMessage(`{}`)}}}
	const kept = "Let me check one more file.\n\n(Not run, because this turn's tool use was over: look.)"
	for _, tc := range []struct {
		name   string
		second model.GenerateResponse
		err    error
		want   string
	}{
		{"answered without tools", model.GenerateResponse{Text: "THE REAL ANSWER"}, nil, "THE REAL ANSWER"},
		{"second fails", model.GenerateResponse{}, model.ErrEndpointDown, kept},
		{"second is only a call", model.GenerateResponse{ToolCalls: leadIn.ToolCalls}, nil, kept},
		{"second is only a call in text", model.GenerateResponse{Text: "<tool_call>{}"}, nil, kept},
	} {
		t.Run(tc.name, func(t *testing.T) {
			finals := 0
			a, _, _ := ceilingAgent(t, false, func(req model.GenerateRequest) (*model.GenerateResponse, error) {
				finals++
				r := tc.second
				if len(req.Tools) > 0 {
					r = leadIn
					return &r, nil
				}
				return &r, tc.err
			})
			res, err := a.Turn(context.Background(), agent.TurnRequest{UserQuery: "go", LoopCeiling: 2})
			if err != nil || finals != 2 || res.Response != tc.want {
				t.Errorf("%d final requests, response %q (err %v), want 2 and %q", finals, res.Response, err, tc.want)
			}
		})
	}
}

func TestFinalAnswer_ALeadInBeforeACallNobodyParsedIsNotTheAnswer(t *testing.T) {
	for _, first := range []string{
		"Let me check one more file.\n[TOOL_CALLS] [{\"name\":\"look\",\"argum",
		"Let me check.\n<|python_tag|>{\"name\":\"look\",\"par",
		"Let me check.\n<invoke name=\"look\">\n</invoke>",
	} {
		for _, second := range []error{nil, model.ErrEndpointDown} {
			finals, want := 0, "THE REAL ANSWER"
			if second != nil {
				want = first
			}
			a, _, _ := ceilingAgent(t, false, func(req model.GenerateRequest) (*model.GenerateResponse, error) {
				finals++
				if len(req.Tools) > 0 {
					return &model.GenerateResponse{Text: first}, nil
				}
				return &model.GenerateResponse{Text: "THE REAL ANSWER"}, second
			})
			res, err := a.Turn(context.Background(), agent.TurnRequest{UserQuery: "go", LoopCeiling: 2})
			if err != nil || finals != 2 || res.Response != want {
				t.Errorf("%q, second %v: %d final requests, response %q (err %v)", first, second, finals, res.Response, err)
			}
		}
	}
}

func TestFinalAnswer_ADeadServerIsAskedOnce(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want int
	}{
		{model.ErrInvalidRequest, 2}, {model.ErrContextOverflow, 2},
		{model.ErrEndpointDown, 1}, {model.ErrRateLimited, 1}, {model.ErrInsufficientBalance, 1}, {model.ErrInternal, 1},
		{errors.New("something else"), 1},
	} {
		finals := 0
		a, _, _ := ceilingAgent(t, false, func(model.GenerateRequest) (*model.GenerateResponse, error) {
			finals++
			return nil, fmt.Errorf("wrapped: %w", tc.err)
		})
		if _, err := a.Turn(context.Background(), agent.TurnRequest{UserQuery: "go", LoopCeiling: 1}); err != nil || finals != tc.want {
			t.Errorf("%v: %d final requests, want %d (err %v)", tc.err, finals, tc.want, err)
		}
	}
}
