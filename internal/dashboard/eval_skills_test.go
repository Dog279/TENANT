package dashboard

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
)

type fakeEffectEvalCtl struct {
	fakeEvalCtl
	effects  map[string]SkillEffectView
	measured []string
	err      error
}

func (f *fakeEffectEvalCtl) SkillEffects() map[string]SkillEffectView { return f.effects }

func (f *fakeEffectEvalCtl) MeasureSkill(name string) (string, error) {
	f.measured = append(f.measured, name)
	if f.err != nil {
		return "", f.err
	}
	return "Measuring " + name + ".", nil
}

func qualityWithSkills(ev EvalControl, sk SkillControl) *Server {
	s := withSession(New(Config{}, nil, nil, nil, nil, nil))
	s.SetEval(ev)
	if sk != nil {
		s.SetSkills(sk)
	}
	return s
}

func someSkills() *fakeSkillCtl {
	return &fakeSkillCtl{skills: []SkillView{
		{Name: "zz-plain-live", Description: "nothing to show", Status: "live", Enabled: true},
		{Name: "summarize-pr", Description: "summarize a pull request", Status: "live", Enabled: true},
		{Name: "triage-bug", Description: "triage an incoming bug", Status: "proposed"},
		{Name: "source-check", Description: "compare two sources", Status: "live", Enabled: true, Untrusted: true, Origin: "agent", Recipe: "1. Compare the keys."},
		{Name: "zz-imported", Description: "a package", Status: "live", Enabled: true, Untrusted: true, Origin: "import"},
		{Name: "zz-gone", Description: "removed", Status: "tombstoned"},
	}}
}

func TestEval_SkillsCard_ShowsWaitingSkillsAndWhatEachIsWorth(t *testing.T) {
	ev := &fakeEffectEvalCtl{fakeEvalCtl: fakeEvalCtl{sched: EvalScheduleView{Desc: "off", Live: true}}, effects: map[string]SkillEffectView{
		"summarize-pr": {Measured: true, Delta: -1.5, Compared: 12, Worse: []string{"fitness-007-multi-tool-chain"}, When: "2026-12-23 15:40"},
		"triage-bug":   {Measured: true, Delta: 3.25, Compared: 12, Better: []string{"fitness-002-sql-count"}, When: "2026-12-23 16:10"},
		"zz-gone":      {Measured: true, Delta: 9},
	}}
	body := get(t, qualityWithSkills(ev, someSkills()), "/eval").Body.String()
	for _, want := range []string{
		"Skills: 2 waiting",
		"triage-bug", "(waiting for your OK)", `<span class="trend-up">&#43;3.2 points</span>`, "12 checks · 1 better · 0 worse · 2026-12-23 16:10", "fitness-002-sql-count",
		"source-check", "(waiting for your review)", "Not measured", "1. Compare the keys.",
		"summarize-pr", "(in use)", `<span class="trend-down">-1.5 points</span>`, "0 better · 1 worse", "fitness-007-multi-tool-chain",
		`action="/eval/skill/measure"`, `<input type="hidden" name="from" value="eval">`, `action="/skills/accept"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the Quality page lacks %q", want)
		}
	}
	for _, not := range []string{"zz-plain-live", "zz-imported", "zz-gone", "disabled>Measure"} {
		if strings.Contains(body, not) {
			t.Errorf("the Quality page shows %q", not)
		}
	}
	if strings.Index(body, "triage-bug") > strings.Index(body, "summarize-pr") || strings.Index(body, "source-check") > strings.Index(body, "summarize-pr") {
		t.Error("the skills that wait should come before the ones in use")
	}
}

func TestEval_SkillsCard_ColoursByChecksThatChangedNotByTheNumber(t *testing.T) {
	ev := &fakeEffectEvalCtl{fakeEvalCtl: fakeEvalCtl{sched: EvalScheduleView{Desc: "off", Live: true}}, effects: map[string]SkillEffectView{
		"summarize-pr": {Measured: true, Delta: -3.75, Compared: 8, Runs: 3, When: "2026-12-23 16:23"},
	}}
	body := get(t, qualityWithSkills(ev, someSkills()), "/eval").Body.String()
	if strings.Contains(body, "held back") {
		t.Error("the page speaks of held-back points when there are none")
	}
	if !strings.Contains(body, `<span class="dim">-3.8 points</span>`) || !strings.Contains(body, "8 checks × 3 runs · 0 better · 0 worse") {
		t.Errorf("a difference with no check changed should be shown plainly, not as a drop:\n%s", body)
	}
	for _, v := range []struct {
		view SkillEffectView
		want string
	}{
		{SkillEffectView{Delta: -3.75}, "steady"},
		{SkillEffectView{Delta: 4, Worse: []string{"a"}}, "down"},
		{SkillEffectView{Delta: -4, Better: []string{"a"}}, "up"},
		{SkillEffectView{Delta: 9, Better: []string{"a"}, Worse: []string{"b"}}, "steady"},
	} {
		if got := v.view.Direction(); got != v.want {
			t.Errorf("direction of %+v = %q, want %q", v.view, got, v.want)
		}
	}
}

func TestEval_SkillsCard_GreysMeasureOutWhenItCannotRun(t *testing.T) {
	plain := &fakeEvalCtl{sched: EvalScheduleView{Desc: "off", Live: true}}
	if body := get(t, qualityWithSkills(plain, someSkills()), "/eval").Body.String(); !strings.Contains(body, "disabled>Measure</button>") {
		t.Error("with no way to measure, the Measure button should be greyed out")
	}

	busy := &fakeEffectEvalCtl{fakeEvalCtl: fakeEvalCtl{sched: EvalScheduleView{Desc: "off", Live: true}},
		effects: map[string]SkillEffectView{"triage-bug": {Running: true}, "source-check": {Failed: "the model did not answer"}}}
	body := get(t, qualityWithSkills(busy, someSkills()), "/eval").Body.String()
	for _, want := range []string{`<span class="loading">Measuring</span>`, "disabled>Measure</button>", "the model did not answer", `data-on-interval__duration.20s="window.location.reload()"`} {
		if !strings.Contains(body, want) {
			t.Errorf("while a skill is being measured the page lacks %q", want)
		}
	}
	if strings.Contains(body, `class="btn sm">Measure</button>`) {
		t.Error("a second measurement can be started while one runs")
	}
}

func TestEval_SkillsCard_SaysWhenNothingWaits(t *testing.T) {
	ev := &fakeEffectEvalCtl{fakeEvalCtl: fakeEvalCtl{sched: EvalScheduleView{Desc: "off"}}, effects: map[string]SkillEffectView{}}
	sk := &fakeSkillCtl{skills: []SkillView{{Name: "zz-plain-live", Status: "live", Enabled: true}}}
	body := get(t, qualityWithSkills(ev, sk), "/eval").Body.String()
	if !strings.Contains(body, "No skills are waiting, and none has been measured.") || strings.Contains(body, "waiting</div>") {
		t.Errorf("an empty skills card should say so:\n%s", body)
	}
	if body := get(t, qualityWithSkills(ev, nil), "/eval").Body.String(); strings.Contains(body, "No skills are waiting") {
		t.Error("with no skills on this Tenant there should be no skills card")
	}
}

func TestEval_MeasureForm_StartsAMeasurement(t *testing.T) {
	ev := &fakeEffectEvalCtl{fakeEvalCtl: fakeEvalCtl{sched: EvalScheduleView{Desc: "off", Live: true}}, effects: map[string]SkillEffectView{}}
	s := qualityWithSkills(ev, someSkills())
	body := inlineAnswer(t, s, "/eval/skill/measure", url.Values{"name": {"triage-bug"}}, "eval-body")
	if len(ev.measured) != 1 || ev.measured[0] != "triage-bug" || !strings.Contains(body, "Measuring triage-bug.") {
		t.Fatalf("measured %v:\n%s", ev.measured, body)
	}
	ev.err = PlainError("A quality check is running.")
	inlineError(t, s, "/eval/skill/measure", url.Values{"name": {"triage-bug"}}, "eval-body", "A quality check is running.")

	plain := qualityWithSkills(&fakeEvalCtl{sched: EvalScheduleView{Desc: "off"}}, someSkills())
	if rec := sendForm(plain.Handler(), http.MethodPost, "/eval/skill/measure", url.Values{"name": {"x"}}, datastar); rec.Code != http.StatusOK {
		t.Errorf("a Tenant that cannot measure answered %d", rec.Code)
	}
}

func TestSkills_AFormFromTheQualityPageAnswersWithTheQualityPage(t *testing.T) {
	sk := someSkills()
	s := qualityWithSkills(&fakeEvalCtl{sched: EvalScheduleView{Desc: "off"}}, sk)
	body := inlineAnswer(t, s, "/skills/accept", url.Values{"name": {"triage-bug"}, "from": {"eval"}}, "eval-body")
	if len(sk.acceptCalls) != 1 || sk.acceptCalls[0] != "triage-bug" || strings.Contains(body, `id="skills-body"`) {
		t.Fatalf("accept calls %v:\n%s", sk.acceptCalls, body)
	}
	inlineAnswer(t, s, "/skills/accept", url.Values{"name": {"triage-bug"}}, "skills-body")

	rec := submitForm(t, s, "/skills/forget", "name=triage-bug&confirm=yes&from=eval")
	if loc := rec.Header().Get("Location"); !strings.HasPrefix(loc, "/eval") || len(sk.forgetCalls) != 1 {
		t.Fatalf("a plain post from the Quality page went to %q, forget calls %v", loc, sk.forgetCalls)
	}
}

func TestEval_SkillsCard_ShowsTheTwoGains(t *testing.T) {
	ev := &fakeEffectEvalCtl{fakeEvalCtl: fakeEvalCtl{sched: EvalScheduleView{Desc: "off", Live: true}}, effects: map[string]SkillEffectView{
		"summarize-pr": {Measured: true, Delta: 12, Gain: 5.1, GainHeldBack: -0.3, Compared: 39, HeldBack: 19, Runs: 3},
	}}
	body := get(t, qualityWithSkills(ev, someSkills()), "/eval").Body.String()
	if want := "&#43;12.0 points</span><span class=\"dim\"> · &#43;5.1 shown · -0.3 held back · 39 checks × 3 runs"; !strings.Contains(body, want) {
		t.Errorf("the Quality page lacks %q", want)
	}
}
