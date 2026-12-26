package improve

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
)

func changeReply(instructions string, skills ...string) string {
	return `{"instructions":[` + instructions + `],"skills":[` + strings.Join(skills, ",") + `],"why":"It closes a gap."}`
}

func skillReply(name, recipe string) string {
	return fmt.Sprintf(`{"name":%q,"description":"When  numbers are compared.","recipe":%q}`, name, recipe)
}

func TestProposeChange(t *testing.T) {
	in := ChangeInput{
		Work:         []CheckEvidence{{Brief: "Close March.", Failed: []FailedPoint{{Point: "The memo gives the total.", Failed: 2, Runs: 3, Why: "no total"}}, Notes: "1. No ranking."}},
		Instructions: []string{"Be brief.", "Cite."},
		Skills:       []ChangedSkill{{"Old Name", "d", "r"}},
	}
	llm := replying("```json\n"+changeReply(`"Be brief.","Say who is  highest."`, skillReply("rank-it", " Rank. "), skillReply("Old Name", "new"))+"\n```", "stop")
	c, err := ProposeChange(context.Background(), llm, in)
	if err != nil || fmt.Sprint(c.Instructions) != "[Be brief. Say who is highest.]" || c.Why != "It closes a gap." || len(c.Skills) != 2 || c.Skills[0] != (ChangedSkill{"rank-it", "When numbers are compared.", "Rank."}) || c.Empty() {
		t.Fatalf("change = %+v, %v", c, err)
	}
	shown := llm.Generated[0].Messages[1].Content
	for _, want := range []string{"Close March.", "The memo gives the total.", "no total", "1. No ranking.", "Be brief.", "Old Name"} {
		if !strings.Contains(shown, want) {
			t.Errorf("the prompt does not hold %q", want)
		}
	}
	for name, reply := range map[string]string{
		"nothing":         changeReply(""),
		"the same as now": changeReply(`"Be brief.","Cite."`),
		"the same skill":  changeReply("", `{"name":"Old Name","description":"d","recipe":"r"}`),
	} {
		if c, err := ProposeChange(context.Background(), replying(reply, "stop"), in); err != nil || !c.Empty() || c.Why == "" {
			t.Errorf("%s: %+v, %v", name, c, err)
		}
	}
	many := strings.TrimSuffix(strings.Repeat(`"x",`, 13), ",")
	for name, tc := range map[string]struct{ reply, finish string }{
		"cut off":        {changeReply("", skillReply("rank-it", "r")), "length"},
		"prose":          {"Sure.", "stop"},
		"no lists":       {`{"why":"x"}`, "stop"},
		"a bad name":     {changeReply("", skillReply("../Rank", "r")), "stop"},
		"a short name":   {changeReply("", skillReply("ab", "r")), "stop"},
		"twice":          {changeReply("", skillReply("rank-it", "r"), skillReply("rank-it", "s")), "stop"},
		"no recipe":      {changeReply("", skillReply("rank-it", " ")), "stop"},
		"a long recipe":  {changeReply("", skillReply("rank-it", strings.Repeat("r", 4001))), "stop"},
		"four skills":    {changeReply("", skillReply("sk-a", "r"), skillReply("sk-b", "r"), skillReply("sk-c", "r"), skillReply("sk-d", "r")), "stop"},
		"thirteen rules": {changeReply(many), "stop"},
		"a blank rule":   {changeReply(`" "`), "stop"},
	} {
		if c, err := ProposeChange(context.Background(), replying(tc.reply, tc.finish), in); !errors.Is(err, ErrChangeUnreadable) || !c.Empty() {
			t.Errorf("%s: %+v, %v", name, c, err)
		}
	}
}

func TestProposeChange_IsToldWhatWasTried(t *testing.T) {
	in := ChangeInput{Tried: []TriedChange{
		{Why: "Newest\n why.", Skills: []string{"rank-it", "sum-it"}, Instructions: 2, Verdict: "no clear gain", Result: "+0.4 shown, -0.3 held back", Lacked: []string{"no total", "no ranking"}},
		{Why: "It was refused.", Skills: []string{"old-it"}, Verdict: "refused"},
	}}
	for i := range 8 {
		in.Tried = append(in.Tried, TriedChange{Why: fmt.Sprintf("reason %d", i), Verdict: "worse"})
	}
	llm := replying(changeReply(""), "stop")
	if _, err := ProposeChange(context.Background(), llm, in); err != nil {
		t.Fatal(err)
	}
	system, shown := llm.Generated[0].Messages[0].Content, llm.Generated[0].Messages[1].Content
	first := strings.Index(shown, "no clear gain (+0.4 shown, -0.3 held back): skills rank-it, sum-it; 2 standing instructions: Newest why. A judge found that the work with this change still lacked: no total | no ranking")
	second := strings.Index(shown, "refused: skills old-it: It was refused.")
	if first < 0 || second < first || !strings.Contains(shown, "reason 5") || strings.Contains(shown, "reason 6") {
		t.Errorf("want the 8 newest, newest first:\n%s", shown)
	}
	if !strings.Contains(system, "already_tried") {
		t.Error("the system text does not say what the list is")
	}
	llm = replying(changeReply(""), "stop")
	if _, err := ProposeChange(context.Background(), llm, ChangeInput{}); err != nil || strings.Contains(llm.Generated[0].Messages[1].Content, "already_tried") {
		t.Errorf("a first loop shows an empty list: %v", err)
	}
}
