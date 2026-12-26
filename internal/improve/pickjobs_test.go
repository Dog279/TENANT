package improve

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

func jobCase(name string, age int, weight int, tools ...string) Case {
	return Case{
		RunID: name, Source: "dashboard", At: time.Unix(1_800_000_000-int64(age)*60, 0), Answer: "done",
		Prompt: name + ": " + strings.Repeat("a request of real length ", 3), Weight: weight, Trouble: weight > 0, Tools: tools,
	}
}

func pickNames(cases []Case) string {
	var out []string
	for _, c := range cases {
		out = append(out, c.RunID)
	}
	return strings.Join(out, " ")
}

func TestPickJobs_TakesOnlyTurnsACheckRunCanReplay(t *testing.T) {
	edit := func(name string, f func(*Case)) Case {
		c := jobCase(name, 5, 0)
		f(&c)
		return c
	}
	cases := []Case{
		jobCase("good", 1, 0, "web_search"),
		jobCase("tool", 2, 0, "web_search", "os_exec"),
		jobCase("known", 3, 0),
		edit("copy", func(c *Case) { c.Prompt = jobCase("good", 1, 0).Prompt }),
		edit("cron", func(c *Case) { c.Source = "cron" }),
		edit("norun", func(c *Case) { c.Source = "" }),
		edit("silent", func(c *Case) { c.Answer = " \n" }),
		edit("short", func(c *Case) { c.Prompt = strings.Repeat("é", 39) + "   " }),
		edit("long", func(c *Case) { c.Prompt = strings.Repeat("x", 20001) }),
		edit("least", func(c *Case) { c.Prompt = strings.Repeat("é", 40) }),
		edit("most", func(c *Case) { c.Prompt = strings.Repeat("é", 20000) }),
	}
	why := map[string]string{}
	got := PickJobs(cases, JobPick{
		Max: 10, Available: func(tool string) bool { return tool == "web_search" },
		Known: map[string]bool{RequestHash(jobCase("known", 3, 0).Prompt): true}, OnSkip: func(c Case, w string) { why[c.RunID] = w },
	})
	if pickNames(got) != "good least most" {
		t.Errorf("picked %s", pickNames(got))
	}
	for id, want := range map[string]string{"tool": "os_exec", "copy": "asks the same", "cron": "cron", "norun": "no run record", "silent": "no final answer", "short": "shorter", "long": "longer"} {
		if !strings.Contains(why[id], want) {
			t.Errorf("%s was skipped with %q, want %q", id, why[id], want)
		}
	}
	if len(why) != 7 {
		t.Errorf("a known request is skipped silently: %v", why)
	}
	if got := PickJobs([]Case{jobCase("tool", 1, 0, "web_search")}, JobPick{Max: 1}); len(got) != 0 {
		t.Error("with no word on the tools, a turn that used one must not be picked")
	}
}

func TestPickJobs_OrderLimitAndTwoThirds(t *testing.T) {
	trouble := []Case{jobCase("t2new", 1, 2), jobCase("t6", 9, 6), jobCase("t2old", 8, 2), jobCase("t5", 7, 5), jobCase("t1", 2, 1)}
	ordinary := []Case{jobCase("old", 30, 0), jobCase("new", 10, 0), jobCase("mid", 20, 0)}
	for _, tc := range []struct {
		trouble, ordinary, limit int
		want                     string
	}{
		{5, 3, 6, "t6 t5 t2new t2old new mid"},
		{5, 3, 3, "t6 t5 new"},
		{5, 1, 6, "t6 t5 t2new t2old old"},
		{1, 3, 3, "t2new new mid"},
		{0, 3, 2, "new mid"},
		{5, 0, 6, "t6 t5 t2new t2old"},
		{5, 3, 1, "t6"},
		{5, 3, 0, ""},
	} {
		cases := append(append([]Case{}, ordinary[:tc.ordinary]...), trouble[:tc.trouble]...)
		skipped := 0
		got := PickJobs(cases, JobPick{Max: tc.limit, OnSkip: func(Case, string) { skipped++ }})
		if pickNames(got) != tc.want || len(got)+skipped != len(cases) {
			t.Errorf("%s: picked %q and skipped %d", fmt.Sprint(tc), pickNames(got), skipped)
		}
	}
}
