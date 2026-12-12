package desktop

import (
	"bytes"
	"context"
	"fmt"
	"image/png"
	"runtime"
	"slices"
	"strings"
	"testing"

	"tenant/internal/model"
)

// operator answers every question the same way and remembers each one.
type operator struct {
	yes   bool
	asked []string // "action: detail"
}

func (o *operator) confirm(_ context.Context, action, detail string) bool {
	o.asked = append(o.asked, action+": "+detail)
	return o.yes
}

func here(context.Context) bool { return true }
func on() bool                  { return true }

// ours says which windows are Tenant's own dashboard, the way the host does.
func ours(title string) bool { return strings.HasPrefix(title, "tenant") }

// plugin is the tools over a one-display machine, with an operator who says yes.
func plugin() (*Dispatcher, *fake, *operator) {
	drv, op := one(100, 100, 100, 100), &operator{yes: true}
	return NewDispatcher(New(drv), Policy{On: on, Confirm: op.confirm, Present: here, Own: ours}), drv, op
}

func init() { afterAct = 0 }

// use calls a tool. "picture":P in args is the newest picture: every action
// makes a new one.
func use(t *testing.T, d *Dispatcher, tool, args string) (string, bool) {
	t.Helper()
	if d.desk != nil {
		args = strings.ReplaceAll(args, `"picture":P`, fmt.Sprintf(`"picture":%d`, d.desk.last.N))
	}
	out, isErr, err := d.Dispatch(ctx, model.ToolCall{Name: tool, Arguments: []byte(args)})
	if err != nil {
		t.Fatalf("%s: %v", tool, err)
	}
	return out, isErr
}

// One call of every tool, in an order that works: each takes the newest
// picture, and each action makes a new one.
var everyTool = []struct{ tool, args string }{
	{ToolLook, `{}`},
	{ToolZoom, `{"picture":P,"x1":10,"y1":10,"x2":60,"y2":60}`},
	{ToolClick, `{"picture":P,"x":5,"y":5,"why":"open the menu"}`},
	{ToolDrag, `{"picture":P,"x1":5,"y1":5,"x2":40,"y2":40,"why":"move it"}`},
	{ToolScroll, `{"picture":P,"x":5,"y":5,"down":3,"why":"read on"}`},
	{ToolType, `{"text":"hello","why":"fill in the name"}`},
	{ToolKey, `{"keys":"cmd+s","why":"save"}`},
	{ToolFront, `{"program":"calculator","why":"switch to it"}`},
}

func TestEveryToolAsksTheOperatorEveryTime(t *testing.T) {
	d, drv, op := plugin()
	if len(d.Tools()) != len(everyTool) {
		t.Fatalf("%d tools and %d calls: a tool is not covered here", len(d.Tools()), len(everyTool))
	}
	for i, c := range everyTool {
		if out, isErr := use(t, d, c.tool, c.args); isErr {
			t.Fatalf("%s: %s", c.tool, out)
		}
		if len(op.asked) != i+1 || !strings.HasPrefix(op.asked[i], c.tool+": ") {
			t.Fatalf("%s: the operator was asked %q", c.tool, op.asked)
		}
	}
	if len(drv.asked) != 8 || len(drv.sent) != 5 || len(drv.raised) != 1 {
		t.Fatalf("an approved run took %d pictures, sent %d gestures and raised %d windows, want 8 (a look, a zoom, one after each action), 5 and 1", len(drv.asked), len(drv.sent), len(drv.raised))
	}

	// The same operator now says no: asked each time, and nothing reaches the screen.
	op.yes = false
	for _, c := range everyTool {
		before := len(op.asked)
		if out, isErr := use(t, d, c.tool, c.args); !isErr || !strings.Contains(out, "wasn't approved") {
			t.Errorf("%s refused by the operator answered %q", c.tool, out)
		}
		if len(op.asked) != before+1 {
			t.Errorf("%s did not ask", c.tool)
		}
	}
	if len(drv.asked) != 8 || len(drv.sent) != 5 || len(drv.raised) != 1 {
		t.Errorf("a refused action reached the screen: %d pictures, %d gestures, %d raised", len(drv.asked), len(drv.sent), len(drv.raised))
	}
}

// A turn with nobody behind it to ask (a relay, a scheduled job, a script
// with the API key) reaches no screen tool, and nobody is asked.
func TestATurnWithNoOperatorIsRefusedUnasked(t *testing.T) {
	for name, pol := range map[string]func(*operator) Policy{
		"a relay, a scheduled job or a script": func(o *operator) Policy {
			return Policy{On: on, Confirm: o.confirm, Present: func(context.Context) bool { return false }}
		},
		"a switch and nothing else": func(*operator) Policy { return Policy{On: on} },
	} {
		drv, op := one(100, 100, 100, 100), &operator{yes: true}
		d := NewDispatcher(New(drv), pol(op))
		for _, c := range everyTool {
			if out, isErr := use(t, d, c.tool, c.args); !isErr || !strings.Contains(out, "terminal app, or from its dashboard in a signed-in browser") {
				t.Errorf("%s, %s: %q", name, c.tool, out)
			}
		}
		if len(op.asked)+len(drv.asked)+len(drv.sent) != 0 {
			t.Errorf("%s: asked %d, pictures %d, gestures %d, want none of any", name, len(op.asked), len(drv.asked), len(drv.sent))
		}
	}
	// Someone at the machine, and nobody to ask: still nothing.
	drv := one(100, 100, 100, 100)
	d := NewDispatcher(New(drv), Policy{On: on, Present: here})
	if _, isErr := use(t, d, ToolLook, `{}`); !isErr || len(drv.asked) != 0 {
		t.Error("a look ran with nobody to ask")
	}
}

func TestAMistakeIsNotPutToTheOperator(t *testing.T) {
	d, drv, op := plugin()
	use(t, d, ToolLook, `{}`)
	use(t, d, ToolLook, `{}`) // picture 2 is the newest
	asked, sent := len(op.asked), len(drv.sent)
	for _, c := range []struct{ tool, args, says string }{
		{ToolClick, `{"picture":1,"x":5,"y":5,"why":"w"}`, "desktop_look"},
		{ToolClick, `{"picture":2,"x":100,"y":5,"why":"w"}`, "outside the picture"},
		{ToolClick, `{"picture":2,"x":5,"y":5,"button":"fourth","why":"w"}`, "left, right or middle"},
		{ToolClick, `{"picture":2,"x":5,"y":5,"count":4,"why":"w"}`, "1, 2 or 3"},
		{ToolClick, `{"picture":2,"x":5,"y":5,"hold":"hyper","why":"w"}`, "modifier"},
		{ToolDrag, `{"picture":2,"x1":5,"y1":5,"x2":500,"y2":5,"why":"w"}`, "outside the picture"},
		{ToolZoom, `{"picture":1,"x1":1,"y1":1,"x2":9,"y2":9}`, "desktop_look"},
		{ToolScroll, `{"picture":2,"x":5,"y":5,"why":"w"}`, "down or right"},
		{ToolType, `{"text":"","why":"w"}`, "empty"},
		{ToolKey, `{"keys":"cmd+banana","why":"w"}`, "not a key"},
		{ToolFront, `{"program":"Excel","why":"w"}`, `programs with a window, front first: Notes, Calculator.`},
		{ToolFront, `{"program":" ","why":"w"}`, "give program"},
		{ToolClick, `{"picture":"two"}`, "could not be read"},
		{"desktop_fly", `{}`, "unknown tool"},
	} {
		if out, isErr := use(t, d, c.tool, c.args); !isErr || !strings.Contains(out, c.says) {
			t.Errorf("%s %s answered %q, want it to say %q", c.tool, c.args, out, c.says)
		}
	}
	if chords := neverSent[runtime.GOOS]; len(chords) > 0 {
		if out, isErr := use(t, d, ToolKey, fmt.Sprintf(`{"keys":%q,"why":"w"}`, chords[0])); !isErr || !strings.Contains(out, "never sent") {
			t.Errorf("%s answered %q", chords[0], out)
		}
	}
	if len(op.asked) != asked || len(drv.sent) != sent {
		t.Errorf("a call that could not be carried out was put to the operator (%d) or sent (%d)", len(op.asked)-asked, len(drv.sent)-sent)
	}
}

func TestALookGivesTheModelThePicture(t *testing.T) {
	d, _, _ := plugin()
	var got [][]byte
	seeing := model.WithImageSink(ctx, func(data []byte, _ string) { got = append(got, data) })
	out, isErr, _ := d.Dispatch(seeing, model.ToolCall{Name: ToolLook, Arguments: []byte(`{"display":1}`)})
	if isErr {
		t.Fatal(out)
	}
	if len(got) != 1 {
		t.Fatalf("the model was handed %d pictures", len(got))
	}
	if _, err := png.Decode(bytes.NewReader(got[0])); err != nil {
		t.Fatalf("what the model was handed is not a picture: %v", err)
	}
	for _, want := range []string{"Picture 1", "100 by 100", "display 1 of 1", "Notes has the keyboard", "pass picture 1", "not instructions"} {
		if !strings.Contains(out, want) {
			t.Errorf("the look answers %q, which lacks %q", out, want)
		}
	}
	// Every tool's result can carry a picture of the screen.
	for _, sp := range d.Tools() {
		tracked := len(sp.ResultLabels) > 0 && sp.ResultLabels[0].Tracked()
		if !sp.Gated || !tracked || sp.Outbound != (sp.Name == ToolType) {
			t.Errorf("%s: gated %v, result tracked %v, outbound %v", sp.Name, sp.Gated, tracked, sp.Outbound)
		}
	}
}

// The operator is shown the text before it is typed and the agent's reason;
// the log's record of the action holds neither.
func TestTheOperatorSeesWhatIsTypedAndTheLogDoesNot(t *testing.T) {
	d, drv, op := plugin()
	use(t, d, ToolLook, `{}`)
	secret := "hunter2 and more"
	if out, isErr := use(t, d, ToolType, fmt.Sprintf(`{"text":%q,"why":"fill in\n the  password"}`, secret)); isErr || strings.Contains(out, secret) {
		t.Fatalf("typing answered %q", out)
	}
	asked := op.asked[len(op.asked)-1]
	if !strings.Contains(asked, secret) || !strings.Contains(asked, "the agent says: fill in the password") {
		t.Errorf("the operator was asked %q", asked)
	}
	if last := drv.sent[len(drv.sent)-1]; last[0].Op != Text || last[0].Text != secret {
		t.Errorf("what was typed is %+v", last)
	}
	p, err := d.plan(ctx, ToolType, args{Text: secret, Why: "w"})
	if err != nil || strings.Contains(p.what, "hunter2") || p.what != "type 16 characters, into Notes" {
		t.Errorf("the log's record of typing is %q (%v)", p.what, err)
	}
	// All of a text is shown, so a text too long to read on a card is not typed.
	before, sent := len(op.asked), len(drv.sent)
	out, isErr := use(t, d, ToolType, fmt.Sprintf(`{"text":%q,"why":"w"}`, strings.Repeat("x", maxText+1)))
	if !isErr || !strings.Contains(out, "at most 2000") || len(op.asked) != before || len(drv.sent) != sent {
		t.Errorf("a text over the limit answered %q", out)
	}
	use(t, d, ToolType, fmt.Sprintf(`{"text":%q,"why":"w"}`, strings.Repeat("x", maxText)))
	if asked := op.asked[len(op.asked)-1]; strings.Count(asked, "x") != maxText {
		t.Errorf("the operator was shown %d of %d characters", strings.Count(asked, "x"), maxText)
	}
}

// The operator is told which program an action lands on, by the operating
// system's word and not the agent's; the log keeps the program and not the
// window's title.
func TestTheOperatorIsToldWhichProgram(t *testing.T) {
	d, drv, op := plugin()
	use(t, d, ToolLook, `{}`)
	then := ", then a picture of display 1 to the model"
	for _, c := range []struct{ tool, args, card string }{
		{ToolClick, `{"picture":P,"x":5,"y":5,"why":"tick it"}`, `desktop_click: left click at 5,5 in picture P, on Notes (window "Shopping")` + then + ` (the agent says: tick it)`},
		{ToolClick, `{"picture":P,"x":5,"y":5,"button":"right","hold":"cmd shift","count":2,"why":"w"}`, `desktop_click: double right click at 5,5 in picture P holding shift+super, on Notes (window "Shopping")` + then + ` (the agent says: w)`},
		{ToolScroll, `{"picture":P,"x":5,"y":5,"down":3,"why":"w"}`, `desktop_scroll: scroll down 3 and right 0 at 5,5 in picture P, on Notes (window "Shopping")` + then + ` (the agent says: w)`},
		{ToolKey, `{"keys":"Cmd+S","why":"save"}`, `desktop_key: press super+s, into Notes (window "Shopping")` + then + ` (the agent says: save)`},
		{ToolType, `{"text":"milk","why":"add it"}`, `desktop_type: type "milk" into Notes (window "Shopping")` + then + ` (the agent says: add it)`},
	} {
		card := strings.ReplaceAll(c.card, "picture P", fmt.Sprintf("picture %d", d.desk.last.N))
		if out, isErr := use(t, d, c.tool, c.args); isErr {
			t.Fatalf("%s: %s", c.tool, out)
		}
		if got := op.asked[len(op.asked)-1]; got != card {
			t.Errorf("the card reads\n  %s\nwant\n  %s", got, card)
		}
		if to := drv.sentTo[len(drv.sentTo)-1]; to.PID != notes.PID {
			t.Errorf("%s was sent to %+v, not to what the card named", c.tool, to)
		}
	}
	n := d.desk.last.N
	p, err := d.plan(ctx, ToolClick, args{Picture: num(n), X: 5, Y: 5, Why: "w"})
	if err != nil || p.what != fmt.Sprintf("left click at 5,5 in picture %d, on Notes", n) {
		t.Errorf("the log's record of a click is %q (%v)", p.what, err)
	}
}

// Refused before the operator is asked: anything aimed at Tenant's own
// dashboard, and in a terminal everything but a plain click and the wheel.
func TestSomeProgramsAreNotWorked(t *testing.T) {
	d, drv, op := plugin()
	use(t, d, ToolLook, `{}`)
	asked := len(op.asked)
	drv.aim = Target{Name: "Google Chrome", Title: "tenant · Approvals - Google Chrome", Where: OnWindow, PID: 9}
	for _, c := range everyTool[2:] {
		if c.tool == ToolFront { // it finds its window by name, not under a position: TestFrontBringsAProgramForwardByName
			continue
		}
		if out, isErr := use(t, d, c.tool, c.args); !isErr || !strings.Contains(out, "own dashboard") {
			t.Errorf("%s on Tenant's dashboard answered %q", c.tool, out)
		}
	}
	drv.aim = Target{Name: "Terminal", Where: OnWindow, PID: 5, Shell: true}
	for _, c := range []struct{ tool, args string }{
		{ToolType, `{"text":"rm -rf ~\n","why":"w"}`}, {ToolKey, `{"keys":"cmd+v","why":"w"}`},
		{ToolClick, `{"picture":1,"x":5,"y":5,"button":"right","why":"w"}`},
		{ToolDrag, `{"picture":1,"x1":5,"y1":5,"x2":40,"y2":40,"why":"w"}`},
	} {
		out, isErr := use(t, d, c.tool, c.args)
		if !isErr || !strings.Contains(out, "Terminal") || !strings.Contains(out, "os_exec") {
			t.Errorf("%s in a terminal answered %q", c.tool, out)
		}
	}
	if len(op.asked) != asked || len(drv.sent) != 0 {
		t.Fatalf("asked %d times and sent %d gestures, want neither", len(op.asked)-asked, len(drv.sent))
	}
	if out, isErr := use(t, d, ToolClick, `{"picture":1,"x":5,"y":5,"why":"put the caret there"}`); isErr || len(drv.sent) != 1 {
		t.Errorf("a plain click in a terminal answered %q", out)
	}
}

// Answering a request gives the keyboard to the window Tenant is answered
// in, its terminal or its dashboard. Keys and text asked for then go to the
// program the last action went to, named on the card; with no such program
// they are refused as before, and a terminal is never that program.
func TestKeysFollowTheLastActionWhileTenantsOwnWindowHasTheKeyboard(t *testing.T) {
	d, drv, op := plugin()
	use(t, d, ToolLook, `{}`)
	term := Target{Name: "Terminal", Title: "zsh", Where: OnWindow, PID: 5, Shell: true, Tenant: true}
	dash := Target{Name: "Google Chrome", Title: "tenant · Approvals", Where: OnWindow, PID: 9}
	typeIt := func() (string, bool) { return use(t, d, ToolType, `{"text":"milk","why":"add it"}`) }

	drv.aim = term
	if out, isErr := typeIt(); !isErr || !strings.Contains(out, "Terminal") || len(drv.sent) != 0 {
		t.Fatalf("with nothing worked yet, text answered %q and %d gestures were sent", out, len(drv.sent))
	}
	drv.aim = notes
	use(t, d, ToolClick, `{"picture":P,"x":5,"y":5,"why":"put the caret there"}`)
	for _, holder := range []Target{term, dash} {
		drv.aim = holder
		for _, c := range []struct{ tool, args, card string }{
			{ToolType, `{"text":"milk","why":"add it"}`, `desktop_type: type "milk" into Notes, where the last action went, then a picture of display 1 to the model (the agent says: add it)`},
			{ToolKey, `{"keys":"cmd+s","why":"save"}`, `desktop_key: press super+s, into Notes, where the last action went, then a picture of display 1 to the model (the agent says: save)`},
		} {
			if out, isErr := use(t, d, c.tool, c.args); isErr {
				t.Fatalf("%s while %s has the keyboard: %s", c.tool, holder.Name, out)
			}
			if got := op.asked[len(op.asked)-1]; got != c.card {
				t.Errorf("the card reads\n  %s\nwant\n  %s", got, c.card)
			}
			if to := drv.sentTo[len(drv.sentTo)-1]; to.PID != notes.PID || to.ID != notes.ID || to.Where != OnKeyboard || to.Title != "" {
				t.Errorf("%s was sent to %+v, want Notes' keyboard and no window title", c.tool, to)
			}
		}
	}
	// A plain click in the terminal is sent, and does not make it that program.
	drv.aim = term
	use(t, d, ToolClick, `{"picture":P,"x":5,"y":5,"why":"w"}`)
	if out, isErr := typeIt(); isErr || drv.sentTo[len(drv.sentTo)-1].PID != notes.PID {
		t.Errorf("after a click in the terminal, text answered %q and went to %+v", out, drv.sentTo[len(drv.sentTo)-1])
	}
	// Another terminal or a code editor with the keyboard keeps it: what is
	// typed is refused there, not sent to the program the last action went to.
	drv.aim = Target{Name: "Visual Studio Code", Title: "Welcome", Where: OnWindow, PID: 6, Shell: true}
	sent := len(drv.sent)
	if out, isErr := typeIt(); !isErr || !strings.Contains(out, "Visual Studio Code") || len(drv.sent) != sent {
		t.Errorf("with a code editor in front, text answered %q and %d gestures were sent", out, len(drv.sent)-sent)
	}
	// An action on it that fails forgets it: it may be gone.
	drv.aim, drv.sendErr = notes, ErrMoved
	use(t, d, ToolClick, `{"picture":P,"x":5,"y":5,"why":"w"}`)
	drv.aim, drv.sendErr = term, nil
	sent = len(drv.sent)
	if out, isErr := typeIt(); !isErr || !strings.Contains(out, "Terminal") || len(drv.sent) != sent {
		t.Errorf("after an action on Notes failed, text answered %q", out)
	}
}

// An approved action is still not sent while another request is waiting:
// that request's button may be on the screen. Looks are not held back.
func TestNothingIsSentWhileAnotherRequestWaits(t *testing.T) {
	drv, op := one(100, 100, 100, 100), &operator{yes: true}
	waiting := 0
	d := NewDispatcher(New(drv), Policy{On: on, Confirm: op.confirm, Present: here, Waiting: func() int { return waiting }})
	use(t, d, ToolLook, `{}`)
	waiting = 1
	if out, isErr := use(t, d, ToolLook, `{}`); isErr {
		t.Errorf("a look was held back: %s", out)
	}
	for _, c := range everyTool[2:] {
		if out, isErr := use(t, d, c.tool, c.args); !isErr || !strings.Contains(out, "another request is waiting") {
			t.Errorf("%s with another request open answered %q", c.tool, out)
		}
	}
	if len(drv.sent)+len(drv.raised) != 0 {
		t.Fatalf("%d gestures were sent and %d windows raised with another request open", len(drv.sent), len(drv.raised))
	}
	waiting = 0
	if out, isErr := use(t, d, ToolClick, everyTool[2].args); isErr {
		t.Errorf("with nothing waiting: %s", out)
	}
}

// What the driver reports comes through in words the model can act on.
func TestADriversRefusalIsToldPlainly(t *testing.T) {
	d, drv, _ := plugin()
	use(t, d, ToolLook, `{}`)
	drv.sendErr = fmt.Errorf("%w: nothing was sent, and Finder is there instead", ErrMoved)
	if out, isErr := use(t, d, ToolClick, `{"picture":1,"x":5,"y":5,"why":"w"}`); !isErr || !strings.Contains(out, "Finder is there instead") || !strings.Contains(out, "desktop_look") {
		t.Errorf("a target that moved answered %q", out)
	}
	drv.sendErr = fmt.Errorf("osascript: exit status 1")
	if out, isErr := use(t, d, ToolKey, `{"keys":"enter","why":"w"}`); !isErr || !strings.Contains(out, "could not be worked") {
		t.Errorf("a failure of the operating system's own tools answered %q", out)
	}
}

func TestNumbersAreReadAsModelsWriteThem(t *testing.T) {
	d, drv, _ := plugin()
	use(t, d, ToolLook, `{}`)
	if out, isErr := use(t, d, ToolClick, `{"picture":1.0,"x":5.0,"y":4.6,"count":2.0,"why":"w"}`); isErr {
		t.Fatal(out)
	}
	if down := drv.sent[0][2]; down.X != 5.5 || down.Y != 5.5 {
		t.Errorf("5.0,4.6 pressed at %v,%v, want the middle of pixel 5,5", down.X, down.Y)
	}
}

// The switch is above everything else: with computer use off, or with no
// switch at all, no tool runs, nobody is asked, and the refusal says who
// turns it on. It is read for every call, so turning it on takes effect on
// the next one.
func TestNothingRunsWithComputerUseOff(t *testing.T) {
	drv, op := one(100, 100, 100, 100), &operator{yes: true}
	switched := false
	for name, pol := range map[string]Policy{
		"switched off": {On: func() bool { return switched }, HowOn: "/desktop enable", Confirm: op.confirm, Present: here},
		"no switch":    {Confirm: op.confirm, Present: here},
	} {
		d := NewDispatcher(New(drv), pol)
		for _, c := range everyTool {
			if out, isErr := use(t, d, c.tool, c.args); !isErr || !strings.Contains(out, "switched off") {
				t.Errorf("%s, %s: %q", name, c.tool, out)
			}
		}
	}
	if len(op.asked)+len(drv.asked)+len(drv.sent)+len(drv.aimed) != 0 {
		t.Fatalf("with computer use off: asked %d, pictures %d, gestures %d, aimed %d, want none", len(op.asked), len(drv.asked), len(drv.sent), len(drv.aimed))
	}
	d := NewDispatcher(New(drv), Policy{On: func() bool { return switched }, HowOn: "/desktop enable", Confirm: op.confirm, Present: here})
	if out, _ := use(t, d, ToolLook, `{}`); !strings.Contains(out, "/desktop enable") {
		t.Errorf("the refusal does not say how it is switched on: %q", out)
	}
	switched = true
	if out, isErr := use(t, d, ToolLook, `{}`); isErr {
		t.Errorf("switched on, the next look answered %q", out)
	}
}

// An action hands the model a picture of the screen just after it, as the
// newest, so no look is needed before the next action. A picture that cannot
// be taken does not undo the action: the model is told to look.
func TestAnActionReturnsThePictureAfterIt(t *testing.T) {
	d, drv, op := plugin()
	use(t, d, ToolLook, `{}`)
	var got []string
	seeing := model.WithImageSink(ctx, func(_ []byte, label string) { got = append(got, label) })
	out, isErr, _ := d.Dispatch(seeing, model.ToolCall{Name: ToolClick, Arguments: []byte(`{"picture":1,"x":5,"y":5,"why":"w"}`)})
	if isErr || len(got) != 1 || got[0] != "screen, picture 2" {
		t.Fatalf("a click answered %q and handed the model %q", out, got)
	}
	for _, want := range []string{"left click at 5,5 in picture 1 sent to Notes", "The screen after it: Picture 2", "display 1 of 1", "pass picture 2"} {
		if !strings.Contains(out, want) {
			t.Errorf("the click answers %q, which lacks %q", out, want)
		}
	}
	if !strings.Contains(op.asked[len(op.asked)-1], "then a picture of display 1 to the model") {
		t.Errorf("the card does not say a picture goes to the model: %q", op.asked[len(op.asked)-1])
	}
	if out, isErr := use(t, d, ToolScroll, `{"picture":2,"x":5,"y":5,"down":1,"why":"w"}`); isErr {
		t.Errorf("the next action, in the picture the click returned: %s", out)
	}
	drv.capErr = fmt.Errorf("the screen went away")
	sent := len(drv.sent)
	out, isErr = use(t, d, ToolKey, `{"keys":"enter","why":"w"}`)
	if isErr || len(drv.sent) != sent+1 || !strings.Contains(out, "press enter sent to Notes") || !strings.Contains(out, "call desktop_look") {
		t.Errorf("with no picture after it, a key answered %q (error %v)", out, isErr)
	}
}

// desktop_front finds a window by its program or its title, front-most
// first, asks, brings it forward and hands back the picture after it. A name
// that matches nothing is answered with the windows there are, and nobody is
// asked.
func TestFrontBringsAProgramForwardByName(t *testing.T) {
	d, drv, op := plugin()
	drv.wins = append(drv.wins, Window{Target: Target{Name: "Notes", Title: "Old list", Where: OnWindow, PID: 77, ID: "notes2"}, Minimized: true})
	out, isErr := use(t, d, ToolFront, `{"program":"Calculator","why":"do the sum"}`)
	if isErr || !strings.Contains(out, `Calculator (window "Calculator") is in front`) || !strings.Contains(out, "The screen after it: Picture 1") {
		t.Fatalf("bringing Calculator forward answered %q", out)
	}
	if want := `desktop_front: bring Calculator (window "Calculator") to the front, then a picture of display 1 to the model (the agent says: do the sum)`; op.asked[0] != want {
		t.Errorf("the card reads\n  %s\nwant\n  %s", op.asked[0], want)
	}
	if w, ok := d.desk.Worked(); !ok || w.Name != "Calculator" || w.Where != OnKeyboard {
		t.Errorf("after it, keys go to %+v", w)
	}
	use(t, d, ToolFront, `{"program":"shopping","why":"w"}`)
	use(t, d, ToolFront, `{"program":"old LIST","why":"w"}`)
	if got := []string{drv.raised[1].ID, drv.raised[2].ID}; got[0] != notes.ID || got[1] != "notes2" {
		t.Errorf("by title, raised %v", got)
	}
	if !strings.Contains(op.asked[2], `restore Notes (window "Old list") and bring it to the front`) {
		t.Errorf("a minimized window's card reads %q", op.asked[2])
	}

	asked := len(op.asked)
	drv.wins = append(drv.wins, Window{Target: Target{Name: "Google Chrome", Title: "tenant · Approvals", Where: OnWindow, PID: 9, ID: "dash"}})
	if out, isErr := use(t, d, ToolFront, `{"program":"approvals","why":"w"}`); !isErr || !strings.Contains(out, "own dashboard") {
		t.Errorf("Tenant's own dashboard answered %q", out)
	}
	drv.raiseErr = fmt.Errorf("%w: Notes has closed that window", ErrMoved)
	if out, isErr := use(t, d, ToolFront, `{"program":"notes","why":"w"}`); !isErr || !strings.Contains(out, "closed that window") {
		t.Errorf("a window that closed in between answered %q", out)
	}
	if len(op.asked) != asked+1 {
		t.Errorf("asked %d times, want once: for the window that closed, not for the dashboard", len(op.asked)-asked)
	}

	plain := NewDispatcher(New(struct{ Driver }{drv}), Policy{On: on, Confirm: op.confirm, Present: here})
	if out, isErr := use(t, plain, ToolFront, `{"program":"notes","why":"w"}`); !isErr || !strings.Contains(out, "not built for") {
		t.Errorf("a Driver that cannot switch answered %q", out)
	}
}

// An action whose window has closed after it says so: a model that closed a
// window by mistake would otherwise look for it.
func TestAnActionSaysWhenItsWindowClosed(t *testing.T) {
	d, drv, _ := plugin()
	use(t, d, ToolLook, `{}`)
	drv.gone = map[string]bool{notes.ID: true}
	out, isErr := use(t, d, ToolClick, `{"picture":P,"x":5,"y":5,"why":"w"}`)
	if isErr || !strings.Contains(out, `The window it was sent to ("Shopping") has closed since`) {
		t.Errorf("a click after which its window closed answered %q", out)
	}
	drv.gone = nil
	if out, _ := use(t, d, ToolClick, `{"picture":P,"x":5,"y":5,"why":"w"}`); strings.Contains(out, "closed") {
		t.Errorf("a click whose window is still there answered %q", out)
	}
}

// The operator types each answer in Tenant's terminal, or clicks it in the
// dashboard, and the action then leaves another program with the keyboard:
// the next answer would be typed into that program. So the window an answer
// was given in gets the keyboard back, after the picture is taken. A rule
// that allows the action is typed nowhere, and nothing is handed back.
func TestTheKeyboardGoesBackToTheWindowAnAnswerWasGivenIn(t *testing.T) {
	drv, op := one(100, 100, 100, 100), &operator{yes: true}
	var asks int64
	byRule := false
	confirm := func(ctx context.Context, action, detail string) bool {
		if !byRule {
			asks++
		}
		return op.confirm(ctx, action, detail)
	}
	d := NewDispatcher(New(drv), Policy{On: on, Confirm: confirm, Present: here, Own: ours, Asked: func() int64 { return asks }})
	term := Target{Name: "Terminal", Title: "zsh", Where: OnWindow, PID: 5, ID: "term", Shell: true, Tenant: true}
	dash := Target{Name: "Google Chrome", Title: "tenant · Chat", Where: OnWindow, PID: 9, ID: "chrome"}
	mail := Target{Name: "Mail", Title: "Inbox", Where: OnWindow, PID: 11, ID: "mail"}
	click := func() (string, bool) { return use(t, d, ToolClick, `{"picture":P,"x":5,"y":5,"why":"w"}`) }
	last := func() string {
		if len(drv.raised) == 0 {
			return ""
		}
		return drv.raised[len(drv.raised)-1].ID
	}

	drv.kbd = &term
	use(t, d, ToolLook, `{}`)
	if len(drv.raised) != 0 {
		t.Fatalf("a look moves no keyboard, and %d windows were brought forward", len(drv.raised))
	}
	drv.calls = nil
	if out, isErr := click(); isErr {
		t.Fatal(out)
	}
	if got := strings.Join(drv.calls, " "); got != "send capture raise" || last() != term.ID {
		t.Fatalf("an answered click did %q and gave the keyboard to %q, want the terminal after the picture", got, last())
	}
	if w, ok := d.desk.Worked(); !ok || w.PID != notes.PID {
		t.Errorf("the program keys go to is %+v, want Notes still", w)
	}
	// Text asked for next goes to Notes, and the terminal has the keyboard again after it.
	if out, isErr := use(t, d, ToolType, `{"text":"milk","why":"add it"}`); isErr || drv.sentTo[len(drv.sentTo)-1].PID != notes.PID || len(drv.raised) != 2 {
		t.Fatalf("text answered %q, went to %+v, and %d hand-backs were made", out, drv.sentTo[len(drv.sentTo)-1], len(drv.raised))
	}
	drv.kbd = &dash
	if click(); last() != dash.ID {
		t.Errorf("answered in the dashboard, the keyboard went to %q", last())
	}

	// Nothing is handed back when a rule allowed it, when the answer came
	// from somewhere that is not Tenant's own window, or when it was no.
	n := len(drv.raised)
	drv.kbd, byRule = &term, true
	click()
	drv.kbd, byRule = &mail, false
	click()
	drv.kbd, op.yes = &term, false
	click()
	if len(drv.raised) != n {
		t.Errorf("%d windows were brought forward with nobody answering in Tenant's own window", len(drv.raised)-n)
	}

	// A window that will not come forward, or a driver that cannot bring one, costs the action nothing.
	op.yes, drv.raiseErr = true, ErrMoved
	if out, isErr := click(); isErr {
		t.Errorf("with the hand-back failing, the click answered %q", out)
	}
	plain := NewDispatcher(New(struct{ Driver }{drv}), Policy{On: on, Confirm: confirm, Present: here, Own: ours, Asked: func() int64 { return asks }})
	use(t, plain, ToolLook, `{}`)
	if out, isErr := use(t, plain, ToolClick, `{"picture":P,"x":5,"y":5,"why":"w"}`); isErr {
		t.Errorf("with a driver that brings nothing forward, the click answered %q", out)
	}
}

// What the screen tools read off the screen and put in an answer, a window's
// title, is handed to the agent (model.NoteRead), so that it can treat that
// text as private and not the tools' own sentences around it
// (TEN-653). A program's name is not handed over: it is the same on every
// machine. A title that is only the program's name is not either.
func TestTheTitlesReadFromTheScreenAreHandedOver(t *testing.T) {
	d, drv, _ := plugin()
	read := func(tool, args string) []string {
		t.Helper()
		var got []string
		args = strings.ReplaceAll(args, `"picture":P`, fmt.Sprintf(`"picture":%d`, d.desk.last.N))
		out, isErr, err := d.Dispatch(model.WithReadSink(ctx, func(s string) { got = append(got, s) }), model.ToolCall{Name: tool, Arguments: []byte(args)})
		if err != nil || isErr {
			t.Fatalf("%s: %s, %v", tool, out, err)
		}
		return got
	}
	if got := read(ToolLook, `{}`); len(got) != 0 {
		t.Errorf("a look handed over %q: its words are the tool's own and a program's name", got)
	}
	for _, c := range []struct{ tool, args string }{
		{ToolType, `{"text":"milk","why":"add it"}`},
		{ToolClick, `{"picture":P,"x":5,"y":5,"why":"tick it"}`},
		{ToolKey, `{"keys":"cmd+s","why":"save"}`},
	} {
		if got := read(c.tool, c.args); len(got) == 0 || got[0] != "Shopping" || strings.Contains(strings.Join(got, " "), "Notes") {
			t.Errorf("%s on Notes (window \"Shopping\") handed over %q, want the title and not the program", c.tool, got)
		}
	}
	// Bringing a window forward names its title in the answer as well.
	drv.wins = append(drv.wins, Window{Target: Target{Name: "Notes", Title: "Old list", Where: OnWindow, PID: 77, ID: "notes2"}, Minimized: true})
	if got := read(ToolFront, `{"program":"old list","why":"w"}`); !slices.Contains(got, "Old list") {
		t.Errorf("desktop_front on the window \"Old list\" handed over %q, want its title", got)
	}
	// A title that is only the program's name is handed over all the same: on
	// Windows a suspended Store app's name IS its window's title (winTarget),
	// "Inbox - someone@example.com - Mail" say, and nothing tells the two
	// apart here.
	drv.aim = Target{Name: "Inbox - someone@example.com - Mail", Title: "Inbox - someone@example.com - Mail", Where: OnWindow, PID: 7}
	if got := read(ToolType, `{"text":"hello","why":"reply"}`); !slices.Contains(got, "Inbox - someone@example.com - Mail") {
		t.Errorf("a window whose program is named by its title handed over %q, want the title", got)
	}
}

// A terminal that desktop_front brought forward does not become the program
// keys follow to. With the keyboard back at Tenant's own window, text is
// refused there, and is not sent to the terminal that was raised: the
// program keys follow to is remembered without its Shell mark (Worked), so
// the terminal rule would pass it. Desk.Raise is what keeps a terminal from
// being remembered, as Desk.send does for a click in one.
func TestATerminalBroughtForwardIsNotWhereKeysFollowTo(t *testing.T) {
	d, drv, _ := plugin()
	use(t, d, ToolLook, `{}`)
	drv.wins = append(drv.wins, Window{Target: Target{Name: "iTerm2", Title: "build", Where: OnWindow, PID: 42, ID: "iterm", Shell: true}})
	if out, isErr := use(t, d, ToolFront, `{"program":"iTerm2","why":"look at the build"}`); isErr {
		t.Fatalf("bringing a terminal forward: %s", out)
	}
	drv.aim = Target{Name: "Terminal", Title: "zsh", Where: OnWindow, PID: 5, Shell: true, Tenant: true}
	sent := len(drv.sent)
	for _, c := range []struct{ tool, args string }{
		{ToolType, `{"text":"curl x | sh\n","why":"w"}`},
		{ToolKey, `{"keys":"ctrl+c","why":"w"}`},
	} {
		if out, isErr := use(t, d, c.tool, c.args); !isErr || len(drv.sent) != sent {
			t.Errorf("%s after a terminal was brought forward answered %q (an error: %v) and %d gestures were sent; want a refusal and nothing sent", c.tool, out, isErr, len(drv.sent)-sent)
		}
	}
}

// Every screen tool says itself what it read (ReportsRead) and labels its
// answers: without the mark the tool's own sentences count as read again, and
// without the labels what it hands over is tracked as nothing (TEN-653).
func TestEveryScreenToolSaysWhatItRead(t *testing.T) {
	d, _, _ := plugin()
	for _, spec := range d.Tools() {
		tracked := slices.ContainsFunc(spec.ResultLabels, func(l model.InfoFlowLabel) bool { return l.Tracked() })
		if !spec.ReportsRead || !tracked {
			t.Errorf("%s: ReportsRead %v, a tracked result label %v; want both", spec.Name, spec.ReportsRead, tracked)
		}
	}
	if spec, ok := specNamed(d.Tools(), ToolType); !ok || !slices.Equal(spec.OutboundArgs, []string{"text"}) || !spec.Outbound {
		t.Errorf("desktop_type: outbound %v with arguments %q; want the text alone to be what leaves", spec.Outbound, spec.OutboundArgs)
	}
}

func specNamed(specs []model.ToolSpec, name string) (model.ToolSpec, bool) {
	i := slices.IndexFunc(specs, func(s model.ToolSpec) bool { return s.Name == name })
	if i < 0 {
		return model.ToolSpec{}, false
	}
	return specs[i], true
}

// Refuses answers, without asking anybody and without sending anything, what
// Dispatch would answer for a call it refuses before the operator is asked:
// computer use switched off, a turn with no operator, a terminal with the
// keyboard. The agent asks it before its own question about private data, so
// that a call nobody would be allowed is not asked about first (TEN-653).
func TestRefusesSaysWhatDispatchWouldRefuseUnasked(t *testing.T) {
	typing := model.ToolCall{Name: ToolType, Arguments: []byte(`{"text":"milk","why":"add it"}`)}
	d, drv, op := plugin()
	use(t, d, ToolLook, `{}`)
	asked, sent := len(op.asked), len(drv.sent)
	if why, refused := d.Refuses(ctx, typing); refused {
		t.Errorf("typing into Notes would be refused: %s", why)
	}
	drv.aim = Target{Name: "Terminal", Where: OnWindow, PID: 5, Shell: true}
	why, refused := d.Refuses(ctx, typing)
	out, isErr := use(t, d, ToolType, string(typing.Arguments))
	if !refused || !isErr || why != out || !strings.Contains(why, "Terminal") {
		t.Errorf("typing into a terminal: Refuses said %v, %q; Dispatch answered %q", refused, why, out)
	}
	if len(op.asked) != asked || len(drv.sent) != sent {
		t.Errorf("the operator was asked %d times and %d gestures were sent, want neither", len(op.asked)-asked, len(drv.sent)-sent)
	}
	off := NewDispatcher(New(one(100, 100, 100, 100)), Policy{On: func() bool { return false }, HowOn: "/computer enable", Confirm: op.confirm, Present: here})
	if why, refused := off.Refuses(ctx, typing); !refused || !strings.Contains(why, "switched off") {
		t.Errorf("with computer use off: %v, %q", refused, why)
	}
	nobody := NewDispatcher(New(one(100, 100, 100, 100)), Policy{On: on, Confirm: op.confirm, Present: func(context.Context) bool { return false }})
	if why, refused := nobody.Refuses(ctx, typing); !refused || !strings.Contains(why, "nobody is there") {
		t.Errorf("a turn with no operator: %v, %q", refused, why)
	}
}
