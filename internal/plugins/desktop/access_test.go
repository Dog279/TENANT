package desktop

import (
	"context"
	"errors"
	"slices"
	"testing"
	"testing/synctest"
	"time"
)

type asker struct {
	*fake
	states   []State
	stateErr error
	onState  func()
	reads    int
	requests []string
	reqErr   error
}

func (a *asker) State(context.Context) (State, error) {
	a.reads++
	if a.onState != nil {
		a.onState()
	}
	if a.stateErr != nil {
		return State{}, a.stateErr
	}
	return a.states[min(a.reads, len(a.states))-1], nil
}

func (a *asker) Request(_ context.Context, what string) error {
	a.requests = append(a.requests, what)
	return a.reqErr
}

var (
	bothOff  = State{Front: "both off"}
	inputOff = State{Screen: true, Front: "input off"}
	bothOn   = State{Screen: true, Input: true, Front: "both on"}
)

func asks(states ...State) *asker { return &asker{fake: &fake{}, states: states} }

func TestAwaitAccessAsksForEachMissingPermissionOnce(t *testing.T) {
	a := asks(bothOff, bothOff, inputOff, inputOff, bothOn)
	var seen []string
	st, err := AwaitAccess(ctx, a, time.Millisecond, func(st State, asked string, err error) bool {
		seen = append(seen, st.Front+"/"+asked)
		return false
	})
	if err != nil || st.Front != bothOn.Front {
		t.Fatalf("AwaitAccess = %+v, %v, want the last state and no error", st, err)
	}
	if want := []string{AccessScreen, AccessInput}; !slices.Equal(a.requests, want) {
		t.Errorf("asked for %q, want %q", a.requests, want)
	}
	if want := []string{"both off/screen", "both off/", "input off/input", "input off/"}; !slices.Equal(seen, want) {
		t.Errorf("the caller saw %q, want %q", seen, want)
	}
}

func TestAwaitAccessAsksNothingWhenBothAreOn(t *testing.T) {
	a := asks(bothOn)
	if st, err := AwaitAccess(ctx, a, time.Hour, nil); err != nil || st.Front != bothOn.Front {
		t.Fatalf("AwaitAccess = %+v, %v", st, err)
	}
	if len(a.requests) != 0 || a.reads != 1 {
		t.Errorf("asked for %q and read the state %d times, want nothing and once", a.requests, a.reads)
	}
}

func TestAwaitAccessEndsWithItsContextStillOff(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, cancel := context.WithTimeout(context.Background(), 5500*time.Millisecond)
		defer cancel()
		a := asks(bothOff)
		st, err := AwaitAccess(c, a, time.Second, nil)
		if !errors.Is(err, context.DeadlineExceeded) || st.Front != bothOff.Front {
			t.Fatalf("AwaitAccess = %+v, %v, want the last state and the context's error", st, err)
		}
		if !slices.Equal(a.requests, []string{AccessScreen}) || a.reads != 6 {
			t.Errorf("asked for %q in %d passes, want the screen once in 6", a.requests, a.reads)
		}
	})
}

func TestAwaitAccessEndsWithoutADeadline(t *testing.T) {
	a := asks(bothOff)
	st, err := AwaitAccess(ctx, a, 0, nil)
	if !errors.Is(err, context.DeadlineExceeded) || st.Front != bothOff.Front || a.reads != accessPasses {
		t.Errorf("AwaitAccess = %+v, %v after %d passes, want it to give up after %d", st, err, a.reads, accessPasses)
	}
}

func TestAwaitAccessStopsWhenNobodyIsLoggedIn(t *testing.T) {
	a := asks()
	a.stateErr = ErrNobody
	if _, err := AwaitAccess(ctx, a, time.Hour, nil); err != ErrNobody {
		t.Errorf("AwaitAccess = %v, want ErrNobody as it is", err)
	}
	if len(a.requests) != 0 {
		t.Errorf("asked for %q with nobody at the screen", a.requests)
	}
}

func TestAwaitAccessKeepsWaitingWhenARequestFails(t *testing.T) {
	a := asks(inputOff, inputOff, bothOn)
	a.reqErr = errors.New("no request was shown")
	var got []error
	st, err := AwaitAccess(ctx, a, time.Millisecond, func(_ State, _ string, err error) bool {
		got = append(got, err)
		return false
	})
	if err != nil || st.Front != bothOn.Front {
		t.Fatalf("AwaitAccess = %+v, %v, want the wait to end well", st, err)
	}
	if !slices.Equal(got, []error{a.reqErr, nil}) || !slices.Equal(a.requests, []string{AccessInput}) {
		t.Errorf("the caller saw %v and %q was asked for, want the error once and input once", got, a.requests)
	}
}

func TestAwaitAccessAsksAgainWhenTold(t *testing.T) {
	a := asks(bothOff, bothOff, bothOff, bothOff, bothOn)
	var asked []string
	_, err := AwaitAccess(ctx, a, time.Millisecond, func(_ State, what string, _ error) bool {
		asked = append(asked, what)
		return len(asked) == 2
	})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{AccessScreen, "", AccessScreen, ""}; !slices.Equal(asked, want) {
		t.Errorf("the passes asked for %q, want %q", asked, want)
	}
	if want := []string{AccessScreen, AccessScreen}; !slices.Equal(a.requests, want) {
		t.Errorf("asked for %q, want %q", a.requests, want)
	}
}

func TestAwaitAccessNeedsADriverThatCanAsk(t *testing.T) {
	if _, err := AwaitAccess(ctx, &fake{}, time.Hour, nil); !errors.Is(err, ErrUnsupported) {
		t.Errorf("AwaitAccess over a driver that cannot ask: %v, want ErrUnsupported", err)
	}
}

func TestAwaitAccessReturnsTheContextsErrorWhenStateFailsAfterIt(t *testing.T) {
	c, cancel := context.WithCancel(context.Background())
	defer cancel()
	a := asks()
	a.stateErr, a.onState = errors.New("signal: killed"), cancel
	if _, err := AwaitAccess(c, a, time.Hour, nil); !errors.Is(err, context.Canceled) || errors.Is(err, ErrFailed) {
		t.Errorf("AwaitAccess = %v, want context.Canceled", err)
	}
	a.onState = nil
	if _, err := AwaitAccess(ctx, a, time.Hour, nil); !errors.Is(err, ErrFailed) || !errors.Is(err, a.stateErr) {
		t.Errorf("AwaitAccess on a live context = %v, want ErrFailed with the reason", err)
	}
}

func TestAwaitAccessDoesNothingOnAnEndedContext(t *testing.T) {
	c, cancel := context.WithCancel(context.Background())
	cancel()
	a := asks(bothOff)
	if _, err := AwaitAccess(c, a, time.Hour, nil); !errors.Is(err, context.Canceled) {
		t.Errorf("AwaitAccess = %v, want context.Canceled", err)
	}
	if a.reads != 0 || len(a.requests) != 0 {
		t.Errorf("read the state %d times and asked for %q, want neither", a.reads, a.requests)
	}
}
