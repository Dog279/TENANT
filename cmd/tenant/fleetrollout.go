package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"tenant/internal/fleet"
	"tenant/internal/logs/event"
)

const (
	fleetRollWaiting     = "waiting"
	fleetRollRunning     = "running"
	fleetRollSkipped     = "skipped"
	fleetRollNotStarted  = "not_started"
	fleetRollInterrupted = "interrupted"
)

const fleetRolloutLimit = 8

const fleetRolloutCut = "cut short when this Tenant stopped"

type fleetRolloutMachine struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Status string `json:"status"`
	Reason string `json:"reason,omitempty"`
}

type fleetRolloutState struct {
	Started  time.Time             `json:"started"`
	Finished time.Time             `json:"finished,omitzero"`
	Limit    int                   `json:"limit"`
	Version  string                `json:"version,omitempty"`
	Stopped  string                `json:"stopped,omitempty"`
	Machines []fleetRolloutMachine `json:"machines"`
}

func (s fleetRolloutState) Over() bool { return !s.Finished.IsZero() }

type fleetRollout struct {
	updates interface {
		Start(mgr *fleet.Manager, machine string, o fleetUpdateOpts) error
		State(machine string) (fleetUpdateState, bool)
	}

	holds func(mgr *fleet.Manager) bool

	keep func(fleetRolloutState)

	mu   sync.Mutex
	cur  *fleetRolloutState
	stop chan struct{}
	act  *event.Activity
}

func newFleetRollout(u *fleetUpdates) *fleetRollout {
	return &fleetRollout{updates: u, keep: u.keepRollout, holds: func(mgr *fleet.Manager) bool { return fleetManager() == mgr }}
}

func (r *fleetRollout) saved() {
	if r.keep != nil && r.cur != nil {
		out := *r.cur
		out.Machines = slices.Clone(r.cur.Machines)
		r.keep(out)
	}
}

func (r *fleetRollout) restore(s fleetRolloutState, at time.Time) (cut bool) {
	s.Machines = slices.Clone(s.Machines)
	if !s.Over() {
		cut = slices.ContainsFunc(s.Machines, func(m fleetRolloutMachine) bool {
			return m.Status == fleetRollRunning || m.Status == fleetRollWaiting
		})
		if cut && s.Stopped == "" {
			s.Stopped = fleetRolloutCut
		}
		for i := range s.Machines {
			switch m := &s.Machines[i]; m.Status {
			case fleetRollRunning:
				m.Status, m.Reason = fleetRollInterrupted, "its update was under way when this Tenant stopped"
			case fleetRollWaiting:
				m.Status, m.Reason = fleetRollNotStarted, "not started: the rollout was "+s.Stopped
			}
		}
		if s.Finished = at; at.IsZero() {
			s.Finished = time.Now()
		}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.cur != nil && (!r.cur.Over() || !s.Started.After(r.cur.Started)) {
		return false
	}
	r.cur = &s
	r.saved()
	return cut
}

func rolloutCutWords(s fleetRolloutState) string {
	ended, never, mid := rolloutCutCounts(s)
	under, wait := "none was being updated", ""
	if len(mid) > 0 {
		under = "being updated: " + strings.Join(mid, ", ")
		wait = " Before a new rollout, give those a few minutes to link again and say how their update went."
	}
	return fmt.Sprintf("the rollout started %s was cut short when this Tenant stopped, and is not taken up again. Of its %d machines, %d had ended, %d never started, %s. The dashboard's Update page shows each one.%s A new rollout sends nothing to a machine that already runs the version",
		fleetTime(s.Started), len(s.Machines), ended, never, under, wait)
}

func (r *fleetRollout) State() (fleetRolloutState, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.cur == nil {
		return fleetRolloutState{}, false
	}
	out := *r.cur
	out.Machines = slices.Clone(r.cur.Machines)
	return out, true
}

func (r *fleetRollout) Start(mgr *fleet.Manager, machines []fleetRolloutMachine, o fleetUpdateOpts, limit int) error {
	switch {
	case len(machines) == 0:
		return errors.New("a rollout needs at least one machine")
	case limit < 0 || limit > fleetRolloutLimit:
		return errors.New("a rollout updates 1 to 8 machines at once")
	case limit == 0:
		limit = 1
	}
	ms := make([]fleetRolloutMachine, len(machines))
	seen := map[string]bool{}
	for i, m := range machines {
		if seen[m.ID] {
			return errors.New(fleetName(m.Name) + " is named twice in the rollout")
		}
		seen[m.ID] = true
		ms[i] = fleetRolloutMachine{ID: m.ID, Name: m.Name, Status: fleetRollWaiting}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.cur != nil && !r.cur.Over() {
		return errors.New("a rollout is running already: stop it, or wait for it to end")
	}
	o = o.aimed()
	r.cur = &fleetRolloutState{Started: time.Now(), Limit: limit, Version: o.version, Machines: ms}
	r.saved()
	r.stop = make(chan struct{})
	names := make([]string, len(ms))
	for i, m := range ms {
		names[i] = fleetName(m.Name)
	}
	_, r.act = event.Start(context.Background(), fleet.Rollout, "version", cmp.Or(o.version, "the latest release"),
		"machines", len(ms), "limit", limit, "names", strings.Join(names, ", "))
	go r.run(mgr, r.cur, o, r.stop, fleetUpdatePoll)
	return nil
}

func (r *fleetRollout) Stop() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.cur == nil || r.cur.Over() {
		return false
	}
	if r.cur.Stopped == "" {
		r.cur.Stopped = "stopped by the operator"
		r.saved()
		close(r.stop)
	}
	return true
}

func (r *fleetRollout) set(s *fleetRolloutState, i int, status, reason string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	s.Machines[i].Status, s.Machines[i].Reason = status, reason
	if (status == fleetUpdRolledBack || status == fleetUpdFailed) && s.Stopped == "" {
		s.Stopped = "stopped at " + fleetName(s.Machines[i].Name)
	}
	r.saved()
	if status != fleetRollRunning {
		rolloutMachineEnded(s.Machines[i])
	}
}

func rolloutMachineEnded(m fleetRolloutMachine) {
	fleet.RolloutMachine.Log(context.Background(), "name", fleetName(m.Name), "machine", m.ID, "status", m.Status, "reason", m.Reason)
}

func (r *fleetRollout) rolloutEnded(s *fleetRolloutState) {
	if r.act == nil {
		return
	}
	var done, skipped, failed, never int
	for _, m := range s.Machines {
		switch m.Status {
		case fleetUpdDone:
			done++
		case fleetRollSkipped:
			skipped++
		case fleetRollNotStarted:
			never++
		default:
			failed++
		}
	}
	var err error
	if failed > 0 {
		err = errors.New(cmp.Or(s.Stopped, "a machine's update did not go through"))
	}
	r.act.End(&err, "done", done, "skipped", skipped, "failed", failed, "not_started", never, "stopped", s.Stopped)
	r.act = nil
}

func (r *fleetRollout) stopped(s *fleetRolloutState) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return s.Stopped
}

func (r *fleetRollout) run(mgr *fleet.Manager, s *fleetRolloutState, o fleetUpdateOpts, stop <-chan struct{}, poll time.Duration) {
	next, inFlight := 0, 0
	for {
		for i := range s.Machines {
			if s.Machines[i].Status != fleetRollRunning {
				continue
			}
			u, ok := r.updates.State(s.Machines[i].ID)
			switch {
			case !ok:
				r.set(s, i, fleetUpdFailed, "its update's progress is no longer held here: how it ended is not known")
			case !u.Over():
				continue
			case u.Stage == fleetUpdRefused:
				r.set(s, i, fleetRollSkipped, lastLine(u.Lines))
			case u.Stage == fleetUpdDone || u.Stage == fleetUpdRolledBack:
				r.set(s, i, u.Stage, lastLine(u.Lines))
			default:
				r.set(s, i, fleetUpdFailed, lastLine(u.Lines))
			}
			inFlight--
		}
		if r.holds != nil && next < len(s.Machines) && r.stopped(s) == "" && !r.holds(mgr) {
			r.mu.Lock()
			s.Stopped = "stopped when this Tenant no longer held the fleet's links"
			r.saved()
			r.mu.Unlock()
		}
		for inFlight < s.Limit && next < len(s.Machines) && r.stopped(s) == "" {
			if err := r.updates.Start(mgr, s.Machines[next].ID, o); err != nil {
				r.set(s, next, fleetRollSkipped, err.Error())
			} else {
				r.set(s, next, fleetRollRunning, "")
				inFlight++
			}
			next++
		}
		if inFlight == 0 && (next == len(s.Machines) || r.stopped(s) != "") {
			r.mu.Lock()
			for i := next; i < len(s.Machines); i++ {
				s.Machines[i].Status = fleetRollNotStarted
				s.Machines[i].Reason = "not started: the rollout was " + s.Stopped
				rolloutMachineEnded(s.Machines[i])
			}
			s.Finished = time.Now()
			r.saved()
			r.rolloutEnded(s)
			r.mu.Unlock()
			return
		}
		select {
		case <-time.After(poll):
		case <-stop:
			stop = nil
		}
	}
}

func rolloutCutCounts(s fleetRolloutState) (ended, never int, mid []string) {
	for _, m := range s.Machines {
		switch m.Status {
		case fleetRollInterrupted:
			mid = append(mid, fleetName(m.Name))
		case fleetRollNotStarted:
			never++
		default:
			ended++
		}
	}
	return ended, never, mid
}

func lastLine(lines []string) string {
	if len(lines) == 0 {
		return ""
	}
	return lines[len(lines)-1]
}
