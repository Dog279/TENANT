package dashboard

import (
	"errors"
	"net/url"
	"strings"
	"testing"
)

type fakeLoopEvalCtl struct {
	fakeEvalCtl
	view  *LoopsView
	calls []string
}

func (f *fakeLoopEvalCtl) Loops() *LoopsView { return f.view }

func (f *fakeLoopEvalCtl) act(verb, when, state string) error {
	f.calls = append(f.calls, verb+" "+when)
	for i := range f.view.Loops {
		if l := &f.view.Loops[i]; l.ID == when && (l.Waiting || l.Revert || l.Widen) {
			if l.Why == "stale" {
				l.Failed = "not applied: the skill was edited"
				return errors.New(l.Failed)
			}
			l.Waiting, l.Revert, l.Widen, l.State = false, false, false, state
			return nil
		}
	}
	return errors.New("there is no loop " + when)
}

func (f *fakeLoopEvalCtl) ApplyLoop(when string) error {
	return f.act("apply", when, "kept · Live")
}

func (f *fakeLoopEvalCtl) DismissLoop(when string) error {
	return f.act("dismiss", when, "kept · Dismissed")
}

func (f *fakeLoopEvalCtl) RevertLoop(when string) error {
	return f.act("revert", when, "worse · Reverted")
}

func (f *fakeLoopEvalCtl) KeepLoop(when string) error {
	return f.act("keep", when, "worse · Kept by you")
}

func (f *fakeLoopEvalCtl) WidenLoop(when string) error {
	return f.act("widen", when, "kept · Live for the agent too")
}

func (f *fakeLoopEvalCtl) RunLoop() (string, error) {
	if f.view.Running {
		return "", PlainError("A loop is already running.")
	}
	f.view.Running = true
	return "Loop started.", nil
}

func loopsCtl(rows ...LoopView) *fakeLoopEvalCtl {
	return &fakeLoopEvalCtl{fakeEvalCtl: fakeEvalCtl{sched: EvalScheduleView{Desc: "off", Live: true}}, view: &LoopsView{Loops: rows}}
}

func waitingRow(id string) LoopView {
	return LoopView{
		ID: id, When: "2026-12-25 20:22", Checks: "own-a, own-b", State: "kept · Waiting for your OK", Waiting: true, Gains: "+5.1 shown · -0.3 held back",
		Why: "It ranks <them>.", Skills: []LoopSkillView{{"rank-it", "When numbers are compared.", "1. Rank."}}, Instructions: []string{"Be brief."},
		Notes: []LoopNoteView{{"own-a", "1. No ranking."}}, Runs: []string{"before: 10/20, 9/20 · after: 16/20, 15/20", "held back · before: 3/5, 3/5 · after: 3/5, 2/5"},
	}
}

func TestEval_LoopsCard_ShowsEachLoop(t *testing.T) {
	ev := loopsCtl(
		LoopView{ID: "r", When: "2026-12-25 21:00", Checks: "own-a", State: "Running: measuring", Skills: []LoopSkillView{{Name: "sum-it"}}},
		waitingRow("w"),
		LoopView{ID: "l", When: "2026-12-24 20:22", Checks: "own-a", State: "kept · Live", Gains: "+2.0", Instructions: []string{"Cite."}},
		LoopView{ID: "d", When: "2026-12-23 20:22", Checks: "own-a", State: "dropped after one run", Gains: "-1.0"},
		LoopView{ID: "c", When: "2026-12-22 20:22", Checks: "own-c", State: "no clear gain", Gains: "1 won · 0 lost · 2 tied", Pairs: []LoopPairView{{"own-c", 1, "won", []string{"X = before: <none>."}}}},
	)
	ev.view.Running = true
	body := get(t, qualityWithSkills(ev, someSkills()), "/eval").Body.String()
	wantAll(t, body,
		"Improvement loops: 1 waiting", "disabled>Run a loop</button>",
		`2026-12-25 21:00 · own-a · sum-it <span class="dim">(Running: measuring)</span>`,
		`2026-12-25 20:22 · own-a, own-b · rank-it &#43; instructions · &#43;5.1 shown · -0.3 held back <span class="dim">(kept · Waiting for your OK)</span>`,
		`2026-12-24 20:22 · own-a · instructions · &#43;2.0 <span class="dim">(kept · Live)</span>`,
		`2026-12-23 20:22 · own-a · -1.0 <span class="dim">(dropped after one run)</span>`,
		`2026-12-22 20:22 · own-c · 1 won · 0 lost · 2 tied <span class="dim">(no clear gain)</span>`, "Pair 1: own-c · won</summary><div>X = before: &lt;none&gt;.</div>",
		"It ranks &lt;them&gt;.", "Skill: rank-it</summary>", "When numbers are compared.", "1. Rank.", "<li>Be brief.</li>", "Reader's notes: own-a</summary>", "1. No ranking.",
		"<div>before: 10/20, 9/20 · after: 16/20, 15/20</div>", "<div>held back · before: 3/5, 3/5 · after: 3/5, 2/5</div>",
		`data-on-interval__duration.20s="window.location.reload()"`,
	)
	if a, d := strings.Count(body, `action="/eval/loop/apply"`), strings.Count(body, `action="/eval/loop/dismiss"`); a != 1 || d != 1 {
		t.Errorf("%d Apply and %d Dismiss buttons, want one of each: only a waiting change has them", a, d)
	}
}

func TestEval_LoopsCard_EmptyAndAbsent(t *testing.T) {
	ev := loopsCtl()
	wantAll(t, get(t, qualityWithSkills(ev, nil), "/eval").Body.String(), "Improvement loops</div>", "No loops yet.", `class="btn sm">Run a loop</button>`)
	ev.view.NoChecks = true
	wantAll(t, get(t, qualityWithSkills(ev, nil), "/eval").Body.String(), "disabled>Run a loop</button>")
	ev.view = nil
	for _, c := range []EvalControl{ev, someChecks()} {
		if body := get(t, qualityWithSkills(c, nil), "/eval").Body.String(); strings.Contains(body, "Improvement loops") {
			t.Errorf("%T: with no loops on this Tenant there should be no card", c)
		}
	}
}

func TestEval_LoopForms_ApplyAndDismiss(t *testing.T) {
	stale := waitingRow("stale")
	stale.Why = "stale"
	ev := loopsCtl(waitingRow("one"), waitingRow("two"), stale)
	s := qualityWithSkills(ev, nil)
	wantAll(t, inlineAnswer(t, s, "/eval/loop/apply", url.Values{"when": {"one"}}, "eval-body"), "Change applied.", "(kept · Live)", "Improvement loops: 2 waiting")
	wantAll(t, inlineAnswer(t, s, "/eval/loop/dismiss", url.Values{"when": {"two"}, "confirm": {"yes"}}, "eval-body"), "Change dismissed.", "(kept · Dismissed)")
	body := sendForm(s.Handler(), "POST", "/eval/loop/apply", url.Values{"when": {"stale"}}, datastar).Body.String()
	wantAll(t, body, `class="toast err"`, "Couldn&#39;t apply that change.", `<div class="risk">not applied: the skill was edited</div>`)
	wantAll(t, sendForm(s.Handler(), "POST", "/eval/loop/apply", url.Values{"when": {"../x"}}, datastar).Body.String(), `class="toast err"`, "Couldn&#39;t apply that change.")
	inlineError(t, s, "/eval/loop/dismiss", url.Values{"when": {"../x"}, "confirm": {"yes"}}, "eval-body", "Couldn't dismiss that change.")
	if got := strings.Join(ev.calls, ","); got != "apply one,dismiss two,apply stale,apply ../x,dismiss ../x" {
		t.Errorf("calls = %q", got)
	}
}

func TestEval_LoopRun_ShowsTheRunAndAFailedStart(t *testing.T) {
	ev := loopsCtl()
	s := qualityWithSkills(ev, nil)
	body := inlineAnswer(t, s, "/eval/loop/run", nil, "eval-body")
	wantAll(t, body, "Loop started.", `<span class="loading">Running</span>`, "disabled>Run a loop</button>", `data-on-interval__duration.20s="window.location.reload()"`)
	inlineError(t, s, "/eval/loop/run", nil, "eval-body", "A loop is already running.")
	ev.view = &LoopsView{Failed: "the lock cannot be made"}
	body = get(t, s, "/eval").Body.String()
	wantAll(t, body, `<span class="risk">the lock cannot be made</span>`, `class="btn sm">Run a loop</button>`)
}

func TestEval_LoopsCard_NamesTheJobOfASuggestion(t *testing.T) {
	ev := loopsCtl(LoopView{ID: "j", When: "2026-12-26 02:00", Job: "<nightly>", State: "suggested, not tested · Waiting for your OK", Waiting: true, Instructions: []string{"Cite."}})
	wantAll(t, get(t, qualityWithSkills(ev, nil), "/eval").Body.String(), "Improvement loops: 1 waiting",
		`2026-12-26 02:00 · job &lt;nightly&gt; · instructions <span class="dim">(suggested, not tested · Waiting for your OK)</span>`)
}

func TestEval_LoopForms_RevertKeepAndWiden(t *testing.T) {
	ev := loopsCtl(
		LoopView{ID: "bad", Job: "nightly", State: "worse · Revert waiting for your OK", Revert: true},
		LoopView{ID: "meh", Job: "nightly", State: "worse · Revert waiting for your OK", Revert: true},
		LoopView{ID: "good", Job: "nightly", State: "kept · Live", Widen: true},
		LoopView{ID: "seen", Job: "nightly", State: "suggested, not tested · Being watched"},
	)
	s := qualityWithSkills(ev, nil)
	body := get(t, s, "/eval").Body.String()
	wantAll(t, body, "Improvement loops: 2 waiting", `class="btn sm">Revert</button>`, `class="btn sm">Keep</button>`, `class="btn sm">Apply to the agent</button>`)
	for path, want := range map[string]int{"revert": 2, "keep": 2, "widen": 1, "apply": 0} {
		if n := strings.Count(body, `action="/eval/loop/`+path+`"`); n != want {
			t.Errorf("%d %s buttons, want %d", n, path, want)
		}
	}
	wantAll(t, inlineAnswer(t, s, "/eval/loop/revert", url.Values{"when": {"bad"}}, "eval-body"), "Change reverted.", "(worse · Reverted)", "Improvement loops: 1 waiting")
	wantAll(t, inlineAnswer(t, s, "/eval/loop/keep", url.Values{"when": {"meh"}}, "eval-body"), "Change kept.", "(worse · Kept by you)")
	body = inlineAnswer(t, s, "/eval/loop/widen", url.Values{"when": {"good"}}, "eval-body")
	wantAll(t, body, "Change applied to your agent.", "(kept · Live for the agent too)")
	if strings.Contains(body, `action="/eval/loop/widen"`) {
		t.Error("the change is offered again")
	}
	wantAll(t, sendForm(s.Handler(), "POST", "/eval/loop/revert", url.Values{"when": {"bad"}}, datastar).Body.String(), `class="toast err"`, "Couldn&#39;t revert that change.")
	if got := strings.Join(ev.calls, ","); got != "revert bad,keep meh,widen good,revert bad" {
		t.Errorf("calls = %q", got)
	}
}
