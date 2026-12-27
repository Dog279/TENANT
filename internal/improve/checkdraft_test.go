package improve

import (
	"context"
	"errors"
	"strings"
	"testing"

	"tenant/internal/model"
	"tenant/internal/model/testllm"
)

func TestDraftCheck(t *testing.T) {
	for _, tc := range []struct {
		name, reply, finish string
		points              int
		whyNot              string
		unreadable          bool
	}{
		{"self-contained", `{"self_contained":true,"why_not":"","points":["a  b","c","d","e"]}`, "stop", 4, "", false},
		{"fenced", "```json\n" + `{"self_contained":true,"points":["a","b}","c","d"]}` + "\n```", "stop", 4, "", false},
		{"not self-contained", `{"self_contained":false,"why_not":"It leans on an earlier file.","points":[]}`, "stop", 0, "It leans on an earlier file.", false},
		{"no decision", `{"points":["a","b","c","d"]}`, "stop", 0, "", true},
		{"too few", `{"self_contained":true,"points":["a"]}`, "stop", 0, "", true},
		{"a blank point", `{"self_contained":true,"points":["a","b","c"," "]}`, "stop", 0, "", true},
		{"cut off", `{"self_contained":true,"points":["a","b","c","d"]}`, "length", 0, "", true},
		{"prose", "Sure.", "stop", 0, "", true},
	} {
		llm := testllm.New()
		llm.GenerateFn = func(context.Context, model.GenerateRequest) (*model.GenerateResponse, error) {
			return &model.GenerateResponse{Text: tc.reply, FinishReason: tc.finish}, nil
		}
		long := "START " + strings.Repeat("detail ", 2000) + "END"
		d, err := DraftCheck(context.Background(), llm, "find the leak", long)
		if errors.Is(err, ErrDraftUnreadable) != tc.unreadable || (err != nil) != tc.unreadable {
			t.Errorf("%s: err = %v", tc.name, err)
		}
		if len(d.Points) != tc.points || d.SelfContained != (tc.points > 0) || d.WhyNot != tc.whyNot {
			t.Errorf("%s: draft = %+v", tc.name, d)
		}
		if tc.points > 0 && d.Points[0] != strings.Join(strings.Fields(d.Points[0]), " ") {
			t.Errorf("%s: point = %q", tc.name, d.Points[0])
		}
		shown := llm.Generated[0].Messages[1].Content
		if !strings.Contains(shown, "find the leak") || !strings.Contains(shown, "START") || !strings.Contains(shown, "END") || len(shown) > gradeTextChars+500 {
			t.Errorf("%s: the model was shown %d characters", tc.name, len(shown))
		}
	}
}

func TestJobCheck_SharesTheDraftsSelfContainedDecision(t *testing.T) {
	for _, tc := range []struct {
		name, reply, finish string
		want                JobVerdict
		unreadable          bool
	}{
		{"self-contained", `{"self_contained":true,"why_not":""}`, "stop", JobVerdict{SelfContained: true}, false},
		{"not self-contained", "```json\n" + `{"self_contained":false,"why_not":"It leans on an earlier file."}` + "\n```", "stop", JobVerdict{WhyNot: "It leans on an earlier file."}, false},
		{"no decision", `{"why_not":""}`, "stop", JobVerdict{}, true},
		{"cut off", `{"self_contained":true}`, "length", JobVerdict{}, true},
		{"prose", "Sure.", "stop", JobVerdict{}, true},
	} {
		llm := testllm.New()
		llm.GenerateFn = func(context.Context, model.GenerateRequest) (*model.GenerateResponse, error) {
			return &model.GenerateResponse{Text: tc.reply, FinishReason: tc.finish}, nil
		}
		v, err := JobCheck(context.Background(), llm, "find the leak", "the seal")
		if v != tc.want || errors.Is(err, ErrDraftUnreadable) != tc.unreadable || (err != nil) != tc.unreadable {
			t.Errorf("%s: %+v, %v", tc.name, v, err)
		}
		if msgs := llm.Generated[0].Messages; !strings.Contains(msgs[1].Content, "find the leak") || !strings.Contains(msgs[1].Content, "the seal") {
			t.Errorf("%s: the model was shown %s", tc.name, msgs[1].Content)
		}
	}
	if !strings.Contains(jobSystem, selfContainedRule) || !strings.Contains(draftSystem, selfContainedRule) || strings.Contains(jobSchema, "points") {
		t.Error("both calls must ask the same question, and the job check must ask for no points")
	}
}
