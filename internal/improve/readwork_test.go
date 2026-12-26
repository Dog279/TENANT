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
		[]ReaderFile{{"ledger.csv", strings.Repeat("s", readSourceChars+7)}},
		[]ReaderFile{{"memo.md", "the memo"}, {"a.csv", strings.Repeat("é", readDeliveredChars+5)}, {"b.csv", strings.Repeat("b", readDeliveredChars)}, {"c.csv", strings.Repeat("c", readDeliveredChars)}, {"d.csv", "d"}})
	if err != nil || notes != strings.TrimSpace(numbered(12)) {
		t.Fatalf("notes = %q, %v", notes, err)
	}
	shown := llm.Generated[0].Messages[1].Content
	for _, want := range []string{"Close March.", "## ledger.csv\n", "## memo.md\nthe memo", "7 more characters", "5 more characters", "1 more files are not shown"} {
		if !strings.Contains(shown, want) {
			t.Errorf("the prompt does not hold %q", want)
		}
	}
	if n := strings.Count(shown, "é") + strings.Count(shown, "bb")*2 + strings.Count(shown, "cc")*2; n > readTotalChars {
		t.Errorf("%d delivered characters shown", n)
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
