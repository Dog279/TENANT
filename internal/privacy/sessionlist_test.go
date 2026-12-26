package privacy

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"tenant/internal/memory/archive"
)

const homeSession, homeMessage = "sess_a", "my address is 221B Baker Street"

func (fx *fixture) sessions(t *testing.T) map[string]archive.SessionInfo {
	t.Helper()
	list, err := archive.NewSessionIndex(archive.NewWriter(fx.d.DataDir), "main").List(30)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]archive.SessionInfo{}
	for _, s := range list {
		out[s.ID] = s
	}
	return out
}

func (fx *fixture) name(t *testing.T, id, title string) {
	t.Helper()
	if err := archive.NewSessionIndex(archive.NewWriter(fx.d.DataDir), "main").Rename(id, title); err != nil {
		t.Fatal(err)
	}
	if got := fx.sessions(t)[id].Title; got != title {
		t.Fatalf("title = %q, want %q", got, title)
	}
}

func TestForgottenSessionLeavesTheSessionList(t *testing.T) {
	fx := newFixture(t)
	ids := func() []string {
		list, err := archive.NewSessionIndex(archive.NewWriter(fx.d.DataDir), "main").List(30)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, s := range list {
			out = append(out, s.ID)
		}
		return out
	}
	if got := ids(); !slices.Equal(got, []string{"sess_b", "sess_a"}) {
		t.Fatalf("sessions = %v", got)
	}
	fx.name(t, homeSession, "Moving house")
	forget(t, fx, Selector{Sessions: []string{homeSession}})
	if got := ids(); !slices.Equal(got, []string{"sess_b"}) {
		t.Errorf("sessions = %v, want only sess_b", got)
	}
	if strings.Contains(fx.archiveText(t), "Moving house") {
		t.Error("the name of a forgotten session is still on disk")
	}
}

func TestForgetTextReachesASessionName(t *testing.T) {
	fx := newFixture(t)
	fx.name(t, "sess_b", "Baker Street plans")
	forget(t, fx, Selector{Match: "baker street"})
	if got := fx.sessions(t)["sess_b"].Title; got != "I like Go" {
		t.Errorf("title = %q, want the first message", got)
	}
	if strings.Contains(strings.ToLower(fx.archiveText(t)), "baker street") {
		t.Error("the forgotten text is still in the archive")
	}
}

func TestForgetOfAnEarlierTurnKeepsASessionName(t *testing.T) {
	for name, c := range map[string]struct{ match, title string }{
		"a turn before the name":         {"noted", "Home"},
		"the turn the name was given in": {"what's the weather", homeMessage},
	} {
		t.Run(name, func(t *testing.T) {
			fx := newFixture(t)
			fx.name(t, homeSession, "Home")
			forget(t, fx, Selector{Match: c.match})
			got := fx.sessions(t)[homeSession]
			if got.Title != c.title || got.Messages != 2 {
				t.Errorf("got %+v, want the title %q and one turn", got, c.title)
			}
		})
	}
}

func TestForgetBeforeTakesANameWithItsSession(t *testing.T) {
	first := time.Date(2026, 5, 10, 9, 0, 0, 0, time.UTC)
	prune := func(t *testing.T, fx *fixture) {
		p, err := Prune(context.Background(), fx.d, Retention{Archive: 90})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := p.Apply(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	before := func(at time.Time) func(*testing.T, *fixture) {
		return func(t *testing.T, fx *fixture) { forget(t, fx, Selector{Before: at}) }
	}
	for name, c := range map[string]struct {
		run  func(*testing.T, *fixture)
		kept bool
	}{
		"after its last line":   {before(first.Add(2 * time.Hour)), false},
		"between its two turns": {before(first.Add(30 * time.Minute)), true},
		"retention":             {prune, false},
	} {
		t.Run(name, func(t *testing.T) {
			fx := newFixture(t)
			fx.name(t, homeSession, "Moving house")
			c.run(t, fx)
			got, ok := fx.sessions(t)[homeSession]
			if ok != c.kept || strings.Contains(fx.archiveText(t), "Moving house") != c.kept {
				t.Errorf("listed %v as %+v, want kept = %v, the name with it", ok, got, c.kept)
			}
			if c.kept && (got.Title != "Moving house" || got.Messages != 2) {
				t.Errorf("got %+v, want the name and one turn", got)
			}
		})
	}
}

func TestForgetTakesATitleTheAgentWroteFromWhatIsForgotten(t *testing.T) {
	for name, c := range map[string]struct {
		sel   Selector
		title string
	}{
		"a turn before the title":  {Selector{Match: "noted"}, "what's the weather"},
		"nothing of this session":  {Selector{Match: "I like Go"}, "Where the user lives"},
		"the turn it was given in": {Selector{Match: "what's the weather"}, homeMessage},
	} {
		t.Run(name, func(t *testing.T) {
			fx := newFixture(t)
			ix := archive.NewSessionIndex(archive.NewWriter(fx.d.DataDir), "main")
			if err := ix.SetAgentTitle(homeSession, "Where the user lives", 4); err != nil {
				t.Fatal(err)
			}
			forget(t, fx, c.sel)
			if got := fx.sessions(t)[homeSession].Title; got != c.title {
				t.Errorf("title = %q, want %q", got, c.title)
			}
			if strings.Contains(fx.archiveText(t), "Where the user lives") != (c.title == "Where the user lives") {
				t.Error("the title on disk does not follow the list")
			}
		})
	}
}
