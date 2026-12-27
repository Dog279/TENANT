package dashboard

import (
	"net/url"
	"strings"
	"testing"
)

type fakeSwitchEvalCtl struct {
	fakeEvalCtl
	SkillEffectControl
	OwnCheckControl
	LoopControl
	set ImproveSettingsView
}

func (f *fakeSwitchEvalCtl) SkillEffects() map[string]SkillEffectView {
	return map[string]SkillEffectView{}
}
func (f *fakeSwitchEvalCtl) OwnChecks() *OwnChecksView            { return &OwnChecksView{} }
func (f *fakeSwitchEvalCtl) Loops() *LoopsView                    { return &LoopsView{} }
func (f *fakeSwitchEvalCtl) ImproveSettings() ImproveSettingsView { return f.set }

func (f *fakeSwitchEvalCtl) SetImproveSwitch(group string, on bool) error {
	if group == QualityGroup {
		f.set.Quality = on
	} else {
		f.set.Improvement = on
	}
	return nil
}

func (f *fakeSwitchEvalCtl) SetImproveLimits(atOnce int, limit string, ask bool) error {
	if limit == "soon" {
		return PlainError("Not a length.")
	}
	f.set.AtOnce, f.set.TimeLimit, f.set.Ask = atOnce, limit, ask
	return nil
}

func TestEval_SwitchesGreyOutAndRefuseTheirOwnGroup(t *testing.T) {
	buttons := map[string][]string{
		QualityGroup:     {"Draft from good answers", "Take in today's work", "Run a quality check now", "Save schedule"},
		ImprovementGroup: {"Run a loop", "Measure"},
	}
	routes := map[string][]string{
		QualityGroup:     {"/eval/schedule", "/eval/run", "/eval/check/draft", "/eval/check/intake"},
		ImprovementGroup: {"/eval/loop/run", "/eval/skill/measure"},
	}
	names := map[string]string{QualityGroup: "Quality", ImprovementGroup: "Improvement"}
	for off, other := range map[string]string{QualityGroup: ImprovementGroup, ImprovementGroup: QualityGroup} {
		ev := &fakeSwitchEvalCtl{fakeEvalCtl: fakeEvalCtl{sched: EvalScheduleView{Desc: "daily at 03:15", Live: true}}, set: ImproveSettingsView{Quality: true, Improvement: true, Live: true, AtOnce: 4, AtOnceMax: 4}}
		s := qualityWithSkills(ev, someSkills())
		if body := get(t, s, "/eval").Body.String(); strings.Contains(body, " disabled>") {
			t.Errorf("with both on something is greyed out:\n%s", body)
		}
		body := inlineAnswer(t, s, "/eval/switch", url.Values{"group": {off}, "on": {"false"}}, "eval-body")
		wantAll(t, body, names[off]+" is off.", names[off]+` <span class="dim">(Off)</span>`, names[other]+` <span class="dim">(On)</span>`)
		for _, b := range buttons[off] {
			if !strings.Contains(body, " disabled>"+b+"</button>") {
				t.Errorf("%s is off and %q is not greyed out", off, b)
			}
		}
		for _, b := range buttons[other] {
			if strings.Contains(body, " disabled>"+b+"</button>") {
				t.Errorf("%s is off and %q of the other group is greyed out", off, b)
			}
		}
		for _, path := range routes[off] {
			inlineError(t, s, path, url.Values{"mode": {"off"}, "name": {"x"}}, "eval-body", names[off]+" is switched off.")
		}
		if ev.runCalls+ev.offCalls != 0 {
			t.Errorf("%s is off and a refused form still ran", off)
		}
		inlineAnswer(t, s, "/eval/switch", url.Values{"group": {off}, "on": {"true"}}, "eval-body")
		if !ev.set.Quality || !ev.set.Improvement {
			t.Errorf("%s was not switched on again: %+v", off, ev.set)
		}
	}
}

func TestEval_LimitsForm(t *testing.T) {
	ev := &fakeSwitchEvalCtl{set: ImproveSettingsView{Quality: true, Improvement: true, AtOnce: 4, AtOnceMax: 4}}
	s := qualityWithSkills(ev, nil)
	wantAll(t, get(t, s, "/eval").Body.String(), `max="4" value="4"`, `<option value="ask">Ask first</option>`, "On · no background jobs")
	body := inlineAnswer(t, s, "/eval/limits", url.Values{"at_once": {"2"}, "time_limit": {"6h"}, "approval": {"ask"}}, "eval-body")
	wantAll(t, body, `max="4" value="2"`, `name="time_limit" value="6h"`, `<option value="ask" selected>Ask first</option>`)
	inlineError(t, s, "/eval/limits", url.Values{"at_once": {"2"}, "time_limit": {"soon"}, "approval": {"ask"}}, "eval-body", "Not a length.")
	for _, f := range []url.Values{{"at_once": {"x"}, "approval": {"ask"}}, {"at_once": {"1"}, "approval": {"maybe"}}} {
		inlineError(t, s, "/eval/limits", f, "eval-body", "Give a number for at once, and Apply or Ask first for kept changes.")
	}
	inlineError(t, s, "/eval/switch", url.Values{"group": {"memory"}, "on": {"false"}}, "eval-body", "Pick Quality or Improvement, on or off.")
	if ev.set.AtOnce != 2 || !ev.set.Ask {
		t.Errorf("a refused form changed %+v", ev.set)
	}
}
