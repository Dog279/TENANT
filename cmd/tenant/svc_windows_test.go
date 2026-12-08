//go:build windows

package main

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/sys/windows/svc"
)

// A serve that ends by itself with an error is a failed service: Execute
// returns the service's own exit code and sends no Stopped, which svc.Run
// sends with that code once Execute has returned. Stopped used to go out
// from here first, with no code, and the SCM took a serve that refused to
// start for a clean stop (Windows Server 2025, 2026-12-07). One that ends
// by itself without an error is stopped.
func TestSvcHandlerServeEndsByItself(t *testing.T) {
	for _, tc := range []struct {
		err      error
		specific bool
		code     uint32
		states   []svc.State
	}{
		{errors.New("refusing to start"), true, svcFailed, []svc.State{svc.StartPending, svc.Running}},
		{nil, false, 0, []svc.State{svc.StartPending, svc.Running, svc.Stopped}},
	} {
		h := &tenantService{budget: time.Second, run: func(context.Context) error { return tc.err }}
		s := make(chan svc.Status, 16)
		specific, code := h.Execute(nil, make(chan svc.ChangeRequest), s)
		close(s)
		var states []svc.State
		for st := range s {
			states = append(states, st.State)
		}
		if specific != tc.specific || code != tc.code || len(states) != len(tc.states) {
			t.Errorf("serve returned %v: Execute = (%v, %d) after %v, want (%v, %d) after %v", tc.err, specific, code, states, tc.specific, tc.code, tc.states)
			continue
		}
		for i := range states {
			if states[i] != tc.states[i] {
				t.Errorf("serve returned %v: statuses %v, want %v", tc.err, states, tc.states)
				break
			}
		}
	}
}

// Stop, Shutdown and PreShutdown each cancel serve once and walk the
// status through Running → StopPending (wait hint = the budget) → Stopped;
// Interrogate echoes the current status; PreShutdown is accepted.
func TestSvcHandler(t *testing.T) {
	for _, cmd := range []svc.Cmd{svc.Stop, svc.Shutdown, svc.PreShutdown} {
		var cancels atomic.Int32
		h := &tenantService{budget: 7 * time.Second, run: func(ctx context.Context) error {
			<-ctx.Done()
			cancels.Add(1)
			return nil
		}}
		r := make(chan svc.ChangeRequest)
		s := make(chan svc.Status, 16)
		done := make(chan struct{})
		go func() { h.Execute(nil, r, s); close(done) }()

		if st := <-s; st.State != svc.StartPending {
			t.Fatalf("%v: first status %v, want StartPending", cmd, st.State)
		}
		running := <-s
		if running.State != svc.Running || running.Accepts&svc.AcceptPreShutdown == 0 || running.Accepts&svc.AcceptStop == 0 || running.Accepts&svc.AcceptShutdown == 0 {
			t.Fatalf("%v: running status %+v", cmd, running)
		}
		r <- svc.ChangeRequest{Cmd: svc.Interrogate}
		if st := <-s; st != running {
			t.Errorf("%v: interrogate echoed %+v, want %+v", cmd, st, running)
		}
		r <- svc.ChangeRequest{Cmd: cmd}
		if st := <-s; st.State != svc.StopPending || st.WaitHint != 7000 {
			t.Errorf("%v: after the control %+v, want StopPending with a 7000 ms hint", cmd, st)
		}
		if st := <-s; st.State != svc.Stopped {
			t.Errorf("%v: final status %v, want Stopped", cmd, st.State)
		}
		<-done
		if n := cancels.Load(); n != 1 {
			t.Errorf("%v: serve's context cancelled %d times, want once", cmd, n)
		}
	}
}
