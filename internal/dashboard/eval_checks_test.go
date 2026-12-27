package dashboard

import (
	"errors"
	"net/url"
	"slices"
	"strings"
	"testing"
)

type fakeCheckEvalCtl struct {
	fakeEvalCtl
	view  *OwnChecksView
	calls []string
}

func (f *fakeCheckEvalCtl) OwnChecks() *OwnChecksView { return f.view }

func (f *fakeCheckEvalCtl) act(verb, id string) error {
	f.calls = append(f.calls, verb+" "+id)
	for i, c := range f.view.Checks {
		if c.ID == id && id != "" {
			f.view.Checks[i].Live = true
			if verb == "dismiss" {
				f.view.Checks = slices.Delete(f.view.Checks, i, i+1)
			}
			return nil
		}
	}
	return errors.New("there is no check " + id)
}

func (f *fakeCheckEvalCtl) AcceptCheck(id string) error  { return f.act("accept", id) }
func (f *fakeCheckEvalCtl) DismissCheck(id string) error { return f.act("dismiss", id) }

func (f *fakeCheckEvalCtl) DraftChecks() (string, error) {
	if f.view.Drafting {
		return "", PlainError("Already drafting.")
	}
	f.view.Drafting = true
	return "Drafting from your good answers.", nil
}

func (f *fakeCheckEvalCtl) IntakeChecks() (string, error) {
	if f.view.Busy() {
		return "", PlainError("Already taking in work.")
	}
	f.view.TakingIn = true
	return "Taking in today's work.", nil
}

func checksCtl(rows ...OwnCheckView) *fakeCheckEvalCtl {
	return &fakeCheckEvalCtl{fakeEvalCtl: fakeEvalCtl{sched: EvalScheduleView{Desc: "off", Live: true}}, view: &OwnChecksView{Checks: rows}}
}

func someChecks() *fakeCheckEvalCtl {
	return checksCtl(
		OwnCheckView{ID: "own-b", Title: "Why does the pump leak?", Request: "Why does the pump leak?\nLook at <the> inlet.", Points: []string{"It names the seal", "It gives the pressure"}},
		OwnCheckView{Broken: "proposed/broken.yaml: not a check"},
		OwnCheckView{ID: "own-a", Title: "List the open orders", Request: "List the open orders", Points: []string{"It lists four orders"}, Work: true, Live: true},
	)
}

func wantAll(t *testing.T, body string, wants ...string) {
	t.Helper()
	for _, want := range wants {
		if !strings.Contains(body, want) {
			t.Errorf("the page lacks %q:\n%s", want, body)
		}
	}
}

func TestEval_ChecksCard_ShowsChecksWithTheirPoints(t *testing.T) {
	body := get(t, qualityWithSkills(someChecks(), someSkills()), "/eval").Body.String()
	wantAll(t, body,
		"Checks from your work: 1 waiting",
		`Why does the pump leak? <span class="dim">(Waiting for your OK)</span>`, "2 points</summary>", "<li>It names the seal</li>", "Look at &lt;the&gt; inlet.",
		`List the open orders <span class="dim">(Live · work)</span>`, "1 point</summary>",
		"proposed/broken.yaml: not a check", `class="btn sm">Draft from good answers</button>`,
	)
	if a, d := strings.Count(body, `action="/eval/check/accept"`), strings.Count(body, `action="/eval/check/dismiss"`); a != 1 || d != 2 {
		t.Errorf("%d Accept and %d Dismiss buttons, want 1 and 2: a live check has no Accept, a broken file has neither", a, d)
	}
	if strings.Index(body, "Skills: 2 waiting") > strings.Index(body, "Checks from your work") {
		t.Error("the checks card should come after the Skills card")
	}
}

func TestEval_ChecksCard_EmptyAndAbsent(t *testing.T) {
	ev := checksCtl()
	wantAll(t, get(t, qualityWithSkills(ev, nil), "/eval").Body.String(), `Checks from your work</div>`, "No checks from your work yet.")
	ev.view = nil
	for _, c := range []EvalControl{ev, &fakeEvalCtl{sched: EvalScheduleView{Desc: "off"}}} {
		if body := get(t, qualityWithSkills(c, nil), "/eval").Body.String(); strings.Contains(body, "Checks from your work") {
			t.Errorf("%T: with no checks on this Tenant there should be no card", c)
		}
	}
}

func TestEval_CheckForms_AcceptAndDismiss(t *testing.T) {
	ev := someChecks()
	s := qualityWithSkills(ev, nil)
	body := inlineAnswer(t, s, "/eval/check/accept", url.Values{"id": {"own-b"}}, "eval-body")
	wantAll(t, body, "Check accepted.", `Why does the pump leak? <span class="dim">(Live)</span>`)
	body = inlineAnswer(t, s, "/eval/check/dismiss", url.Values{"id": {"own-b"}, "confirm": {"yes"}}, "eval-body")
	if !strings.Contains(body, "Check dismissed.") || strings.Contains(body, "Why does the pump leak?") {
		t.Errorf("the dismissed check is still shown:\n%s", body)
	}
	inlineError(t, s, "/eval/check/accept", url.Values{"id": {"../own-a"}}, "eval-body", "Couldn't accept that check.")
	inlineError(t, s, "/eval/check/dismiss", url.Values{"id": {""}, "confirm": {"yes"}}, "eval-body", "Couldn't dismiss that check.")
	if got := strings.Join(ev.calls, ","); got != "accept own-b,dismiss own-b,accept ../own-a,dismiss " {
		t.Errorf("calls = %q", got)
	}
}

func TestEval_CheckDraft_ShowsTheRunAndThenItsResult(t *testing.T) {
	const reload = `data-on-interval__duration.20s="window.location.reload()"`
	ev := checksCtl()
	s := qualityWithSkills(ev, nil)
	body := inlineAnswer(t, s, "/eval/check/draft", nil, "eval-body")
	wantAll(t, body, "Drafting from your good answers.", `<span class="loading">Drafting</span>`, "disabled>Draft from good answers</button>", reload)
	inlineError(t, s, "/eval/check/draft", nil, "eval-body", "Already drafting.")

	ev.view = &OwnChecksView{Done: "2 drafted, 1 not drafted", Failed: "the model did not answer"}
	body = get(t, s, "/eval").Body.String()
	wantAll(t, body, "2 drafted, 1 not drafted", "the model did not answer", `class="btn sm">Draft from good answers</button>`)
	if strings.Contains(body, reload) || strings.Contains(body, `>Drafting</span>`) {
		t.Error("the card still says it is drafting")
	}
}

func TestEval_CheckIntake_ShowsTheRunAndThenItsResult(t *testing.T) {
	const reload = `data-on-interval__duration.20s="window.location.reload()"`
	ev := checksCtl(OwnCheckView{ID: "own-c", Title: "Compare the three quotes", Request: "Compare the three quotes"})
	s := qualityWithSkills(ev, nil)
	body := inlineAnswer(t, s, "/eval/check/intake", nil, "eval-body")
	wantAll(t, body, `<span class="loading">Taking in</span>`, "disabled>Draft from good answers</button>", "disabled>Take in today's work</button>", reload,
		"Compare the three quotes", `<div class="dim">Judged by comparison</div>`)
	inlineError(t, s, "/eval/check/intake", nil, "eval-body", "Already taking in work.")

	ev.view.TakingIn, ev.view.Done = false, "3 taken in, 2 skipped"
	body = get(t, s, "/eval").Body.String()
	wantAll(t, body, "3 taken in, 2 skipped", `class="btn sm">Take in today's work</button>`)
	if strings.Contains(body, reload) {
		t.Error("the card still reloads")
	}
}
