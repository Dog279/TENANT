package main

import (
	"context"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"time"

	"tenant/internal/eval"
	"tenant/internal/improve"
)

type evalSchedule struct {
	mu        sync.Mutex
	due       improve.DueFunc
	desc      string
	forceOnce bool
}

func newEvalSchedule(due improve.DueFunc, desc string) *evalSchedule {
	return &evalSchedule{due: due, desc: desc}
}

func (s *evalSchedule) set(due improve.DueFunc, desc string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.due, s.desc = due, desc
}

func (s *evalSchedule) Desc() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.desc
}

func (s *evalSchedule) ForceOnce() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.forceOnce = true
}

func (s *evalSchedule) Pending() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.forceOnce
}

func (s *evalSchedule) DueFunc() improve.DueFunc {
	return func(lastRun, now time.Time) bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.forceOnce {
			s.forceOnce = false
			return true
		}
		if s.due == nil {
			return false
		}
		return s.due(lastRun, now)
	}
}

func parseEvalAt(s string) (hh, mm int, ok bool) {
	parts := strings.Split(strings.TrimSpace(s), ":")
	if len(parts) != 2 {
		return 0, 0, false
	}
	h, herr := strconv.Atoi(parts[0])
	m, merr := strconv.Atoi(parts[1])
	if herr != nil || merr != nil || h < 0 || h > 23 || m < 0 || m > 59 {
		return 0, 0, false
	}
	return h, m, true
}

func mostRecentAnchor(now time.Time, hh, mm int) time.Time {
	a := time.Date(now.Year(), now.Month(), now.Day(), hh, mm, 0, 0, now.Location())
	if a.After(now) {
		a = a.AddDate(0, 0, -1)
	}
	return a
}

func evalEveryDue(d time.Duration) improve.DueFunc {
	return func(lastRun, now time.Time) bool {
		return lastRun.IsZero() || now.Sub(lastRun) >= d
	}
}

func evalAtDue(hh, mm int) improve.DueFunc {
	return func(lastRun, now time.Time) bool {
		return lastRun.Before(mostRecentAnchor(now, hh, mm))
	}
}

func resolveEvalDue(flagSet bool, flagVal time.Duration, cfgEvery, cfgAt string, log *slog.Logger) (due improve.DueFunc, tickHint time.Duration, desc string) {
	if flagSet {
		if flagVal <= 0 {
			return nil, 0, "off (flag)"
		}
		return evalEveryDue(flagVal), flagVal, "every " + flagVal.String() + " (flag)"
	}
	if at := strings.TrimSpace(cfgAt); at != "" {
		if hh, mm, ok := parseEvalAt(at); ok {
			return evalAtDue(hh, mm), 0, fmt.Sprintf("daily at %02d:%02d", hh, mm)
		}
		if log != nil {
			eval.ScheduleIgnored.Log(context.Background(), "value", at, "effect", "improve.eval_every applies instead")
		}
	}
	if d := resolveEvalCadence(false, 0, cfgEvery, log); d > 0 {
		return evalEveryDue(d), d, "every " + d.String()
	}
	return nil, 0, "off"
}
