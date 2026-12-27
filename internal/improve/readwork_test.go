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

func replying(text, finish string) *testllm.Fake {
	llm := testllm.New()
	llm.GenerateFn = func(context.Context, model.GenerateRequest) (*model.GenerateResponse, error) {
		return &model.GenerateResponse{Text: text, FinishReason: finish}, nil
	}
	return llm
}

func numbered(n int) string {
	var b strings.Builder
	for i := range n {
		fmt.Fprintf(&b, "%d. The memo does not say who is highest.\n", i+1)
	}
	return b.String()
}

func TestReadWork(t *testing.T) {
	llm := replying("\n"+numbered(12), "stop")
	notes, err := ReadWork(context.Background(), llm, "Close March.",
		[]ReaderFile{{Name: "ledger.csv", Text: strings.Repeat("s", readSourceChars+7)}},
		[]ReaderFile{{Name: "memo.md", Text: "the memo"}, {Name: "a.csv", Text: strings.Repeat("é", readDeliveredChars+5)}, {Name: "b.csv", Text: strings.Repeat("b", readDeliveredChars)}, {Name: "c.csv", Text: strings.Repeat("c", readDeliveredChars)}, {Name: "d.csv", Text: "d"}})
	if err != nil || notes != strings.TrimSpace(numbered(12)) {
		t.Fatalf("notes = %q, %v", notes, err)
	}
	shown := llm.Generated[0].Messages[1].Content
	for _, want := range []string{"Close March.", "## ledger.csv\n", "## memo.md\nthe memo", "7 more characters", "## d.csv\nd"} {
		if !strings.Contains(shown, want) {
			t.Errorf("the prompt does not hold %q", want)
		}
	}
	if n := strings.Count(shown, "é") + strings.Count(shown, "bb")*2 + strings.Count(shown, "cc")*2; n > readTotalChars || n < readTotalChars-20 {
		t.Errorf("%d delivered characters shown", n)
	}
	if a, c := strings.Count(shown, "é"), strings.Count(shown, "cc")*2; a < c-2 || a > c+2 {
		t.Errorf("a.csv has %d characters and c.csv %d: the budget is not shared", a, c)
	}
	for name, bad := range map[string]*testllm.Fake{
		"cut off":        replying(numbered(12), "length"),
		"too few":        replying(numbered(5), "stop"),
		"the same again": replying(strings.Repeat("1. x\n", 9), "stop"),
		"prose":          replying("Looks fine.", "stop"),
	} {
		if notes, err := ReadWork(context.Background(), bad, "b", nil, nil); !errors.Is(err, ErrNotesUnreadable) || notes != "" {
			t.Errorf("%s: %q, %v", name, notes, err)
		}
	}
	if _, err := ReadWork(context.Background(), replying("**1.** a\n**2.** b\n3) c\n 4. d\n5. e\n6. f", "stop"), "b", nil, nil); err != nil {
		t.Errorf("another way of numbering: %v", err)
	}
}

func TestReadRuns(t *testing.T) {
	read := func(text, finish string) (string, bool, error) {
		return ReadRuns(context.Background(), replying(text, finish), "Restart it.", []ReaderFile{{Name: "run 1 of 1", Text: "Restarted."}})
	}
	for text, fine := range map[string]bool{
		"The runs did what was asked.":                      true,
		"**The runs did what was asked.**\n\n1. Nothing.":   true,
		"1. In two of three runs no time is given.":         false,
		"1. The runs did what was asked, but run 2 failed.": false,
	} {
		if notes, got, err := read(text, "stop"); err != nil || got != fine || notes != text {
			t.Errorf("%q: %q, fine %v, %v", text, notes, got, err)
		}
	}
	for text, finish := range map[string]string{"Looks good.": "stop", "1. a": "length", "1. " + strings.Repeat("x", readNotesMax): "stop"} {
		if notes, _, err := read(text, finish); !errors.Is(err, ErrNotesUnreadable) || notes != "" {
			t.Errorf("%.20q: %q, %v", text, notes, err)
		}
	}
	llm := replying("1. a", "stop")
	if _, _, err := ReadRuns(context.Background(), llm, "Restart it.", []ReaderFile{{Name: "run 1 of 1", Text: "Restarted."}}); err != nil {
		t.Fatal(err)
	}
	system, user := llm.Generated[0].Messages[0].Content, llm.Generated[0].Messages[1].Content
	if !strings.Contains(system, "\n"+runsFine+".\n") || user != "THE JOB:\nRestart it.\n\nITS RUNS:\n\n## run 1 of 1\nRestarted." {
		t.Errorf("%s\n%s", system, user)
	}
}
