package improve

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"tenant/internal/model"
	"tenant/internal/model/testllm"
)

func comparisonReply(better, margin, xLack, yLack string) string {
	return fmt.Sprintf(`{"better":%q,"margin":%q,"why":"It ranks them.","x_lacks":[%q],"y_lacks":[%q]}`, better, margin, xLack, yLack)
}

func TestCompareWork(t *testing.T) {
	llm := replying("```json\n"+comparisonReply("Y", "clear", " no  total ", "")+"\n```", "stop")
	long := strings.Repeat("é", compareFileChars+5)
	c, err := CompareWork(context.Background(), llm, "Close March.",
		[]ReaderFile{{Name: "memo.md", Text: "THE FIRST"}}, []ReaderFile{{Name: "memo.md", Text: "THE SECOND"}, {Name: "a", Text: long}, {Name: "b", Text: long}, {Name: "c", Text: long}, {Name: "d", Text: "late"}})
	if err != nil || c.Better != BetterY || c.Margin != MarginClear || c.Why != "It ranks them." || fmt.Sprint(c.XLacks) != "[no total]" || len(c.YLacks) != 0 {
		t.Fatalf("comparison = %+v, %v", c, err)
	}
	shown := llm.Generated[0].Messages[1].Content
	last := -1
	for _, want := range []string{"Close March.", "DELIVERY X", "THE FIRST", "DELIVERY Y", "THE SECOND", "more characters", "## d\nlate"} {
		at := strings.Index(shown, want)
		if at <= last {
			t.Errorf("%q is missing or out of order", want)
		}
		last = at
	}
	if n := strings.Count(shown, "é"); n != compareTotalChars-len("THE SECOND")-len("late") {
		t.Errorf("%d characters of the second delivery shown", n)
	}
	for name, tc := range map[string]struct{ reply, finish string }{
		"cut off":         {comparisonReply("X", "clear", "", ""), "length"},
		"prose":           {"X is better.", "stop"},
		"bad JSON":        {`{"better":"X"`, "stop"},
		"another winner":  {comparisonReply("Z", "clear", "", ""), "stop"},
		"no margin given": {`{"better":"X"}`, "stop"},
	} {
		if c, err := CompareWork(context.Background(), replying(tc.reply, tc.finish), "b", nil, nil); !errors.Is(err, ErrComparisonUnreadable) || c.Better != "" {
			t.Errorf("%s: %+v, %v", name, c, err)
		}
	}
	if c, err := CompareWork(context.Background(), replying(comparisonReply("X", "none", "", ""), "stop"), "b", nil, nil); err != nil || c.Better != BetterTie {
		t.Errorf("a winner by no margin: %+v, %v", c, err)
	}
}

func TestCompareBothWays(t *testing.T) {
	for _, tc := range []struct{ name, first, firstMargin, second, secondMargin, want, leaned string }{
		{"both after, one clear", "Y", "slight", "X", "clear", PairAfter, PairAfter},
		{"both after, both slight", "Y", "slight", "X", "slight", PairTie, PairAfter},
		{"the orders disagree", "Y", "clear", "Y", "clear", PairTie, ""},
		{"one tie", "Y", "clear", "tie", "none", PairTie, ""},
		{"both before, clear", "X", "clear", "Y", "clear", PairBefore, PairBefore},
		{"both before, both slight", "X", "slight", "Y", "slight", PairTie, PairBefore},
	} {
		llm := testllm.New()
		llm.GenerateFn = func(_ context.Context, req model.GenerateRequest) (*model.GenerateResponse, error) {
			x, _, _ := strings.Cut(req.Messages[1].Content, "DELIVERY Y")
			if strings.Contains(x, "OLD") {
				return &model.GenerateResponse{Text: comparisonReply(tc.first, tc.firstMargin, "old lack", "new lack")}, nil
			}
			return &model.GenerateResponse{Text: comparisonReply(tc.second, tc.secondMargin, "new lack two", "old lack")}, nil
		}
		res, err := CompareBothWays(context.Background(), llm, "b", []ReaderFile{{Name: "m", Text: "OLD"}}, []ReaderFile{{Name: "m", Text: "NEW"}})
		if err != nil || res.Outcome != tc.want || res.Leaned != tc.leaned || len(res.Reasons) != 2 || len(llm.Generated) != 2 ||
			fmt.Sprint(res.BeforeLacks) != "[old lack]" || strings.Join(res.AfterLacks, "|") != "new lack|new lack two" {
			t.Errorf("%s: %+v, %v", tc.name, res, err)
		}
	}
	if res, err := CompareBothWays(context.Background(), replying("no", "stop"), "b", nil, nil); err == nil || res.Outcome != "" {
		t.Errorf("an unreadable reply: %+v, %v", res, err)
	}
}
