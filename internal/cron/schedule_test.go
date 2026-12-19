package cron

import (
	"testing"
	"time"
)

func mustParse(t *testing.T, spec string) *Schedule {
	t.Helper()
	s, err := Parse(spec)
	if err != nil {
		t.Fatalf("Parse(%q) error: %v", spec, err)
	}
	return s
}

func TestParseRejectsGarbage(t *testing.T) {
	bad := []string{
		"", "   ",
		"* * * *",
		"* * * * * *",
		"60 * * * *",
		"* 24 * * *",
		"* * 0 * *",
		"* * 32 * *",
		"* * * 0 *",
		"* * * 13 *",
		"* * * * 8",
		"30-5 * * * *",
		"*/0 * * * *",
		"*/-1 * * * *",
		"abc * * * *",
		"@every",
		"@every 0s",
		"@every -5m",
		"@every 30s",
		"@bogus",
	}
	for _, spec := range bad {
		if _, err := Parse(spec); err == nil {
			t.Errorf("Parse(%q) = nil error, want rejection", spec)
		}
	}
}

func TestParseAcceptsForms(t *testing.T) {
	good := []string{
		"* * * * *", "0 9 * * *", "*/15 * * * *", "0 9-17/2 * * 1-5",
		"0 0 1,15 * *", "5-30/5 * * * *", "0 0 * * 7", "0 0 * * 0",
		"@hourly", "@daily", "@midnight", "@weekly", "@monthly", "@yearly", "@annually",
		"@every 1m", "@every 30m", "@every 2h",
	}
	for _, spec := range good {
		if _, err := Parse(spec); err != nil {
			t.Errorf("Parse(%q) error: %v", spec, err)
		}
	}
}

func TestNextStrictlyAfterAndMinuteGranular(t *testing.T) {
	s := mustParse(t, "* * * * *")
	in := time.Date(2026, 6, 7, 10, 30, 0, 0, time.Local)
	got := s.Next(in)
	want := time.Date(2026, 6, 7, 10, 31, 0, 0, time.Local)
	if !got.Equal(want) {
		t.Errorf("Next(%v) = %v, want %v", in, got, want)
	}
	in2 := time.Date(2026, 6, 7, 10, 30, 45, 0, time.Local)
	if got := s.Next(in2); !got.Equal(want) {
		t.Errorf("Next(mid-minute) = %v, want %v", got, want)
	}
}

func TestNextDailyAtTime(t *testing.T) {
	s := mustParse(t, "0 9 * * *")
	in := time.Date(2026, 6, 7, 10, 0, 0, 0, time.Local)
	got := s.Next(in)
	want := time.Date(2026, 6, 8, 9, 0, 0, 0, time.Local)
	if !got.Equal(want) {
		t.Errorf("Next = %v, want %v (next day 9am)", got, want)
	}
	in2 := time.Date(2026, 6, 7, 8, 0, 0, 0, time.Local)
	want2 := time.Date(2026, 6, 7, 9, 0, 0, 0, time.Local)
	if got := s.Next(in2); !got.Equal(want2) {
		t.Errorf("Next = %v, want %v (today 9am)", got, want2)
	}
}

func TestNextDomDowOrSemantics(t *testing.T) {
	s := mustParse(t, "0 0 1 * 1")
	in := time.Date(2026, 6, 7, 12, 0, 0, 0, time.Local)
	got := s.Next(in)
	want := time.Date(2026, 6, 8, 0, 0, 0, 0, time.Local)
	if !got.Equal(want) {
		t.Errorf("OR-rule Next = %v, want Monday %v", got, want)
	}
	if got.Weekday() != time.Monday {
		t.Errorf("expected a Monday, got %v", got.Weekday())
	}

	s2 := mustParse(t, "0 0 1 * *")
	got2 := s2.Next(in)
	want2 := time.Date(2026, 7, 1, 0, 0, 0, 0, time.Local)
	if !got2.Equal(want2) {
		t.Errorf("DOM-only Next = %v, want %v", got2, want2)
	}
}

func TestNextWeekdayRange(t *testing.T) {
	s := mustParse(t, "0 9 * * 1-5")
	in := time.Date(2026, 6, 7, 10, 0, 0, 0, time.Local)
	got := s.Next(in)
	if got.Weekday() != time.Monday || got.Hour() != 9 {
		t.Errorf("Next = %v, want Monday 09:00", got)
	}
}

func TestNextImpossibleSpecReturnsZero(t *testing.T) {
	s := mustParse(t, "0 0 31 2 *")
	in := time.Date(2026, 1, 1, 0, 0, 0, 0, time.Local)
	if got := s.Next(in); !got.IsZero() {
		t.Errorf("Next(impossible) = %v, want zero (never)", got)
	}
}

func TestNextLeapDay(t *testing.T) {
	s := mustParse(t, "0 0 29 2 *")
	in := time.Date(2027, 3, 1, 0, 0, 0, 0, time.Local)
	got := s.Next(in)
	want := time.Date(2028, 2, 29, 0, 0, 0, 0, time.Local)
	if !got.Equal(want) {
		t.Errorf("Next leap = %v, want %v", got, want)
	}
}

func TestNextStepAndList(t *testing.T) {
	s := mustParse(t, "*/15 * * * *")
	in := time.Date(2026, 6, 7, 10, 1, 0, 0, time.Local)
	got := s.Next(in)
	want := time.Date(2026, 6, 7, 10, 15, 0, 0, time.Local)
	if !got.Equal(want) {
		t.Errorf("step Next = %v, want %v", got, want)
	}

	s2 := mustParse(t, "0 0 1,15 * *")
	in2 := time.Date(2026, 6, 7, 0, 0, 0, 0, time.Local)
	got2 := s2.Next(in2)
	want2 := time.Date(2026, 6, 15, 0, 0, 0, 0, time.Local)
	if !got2.Equal(want2) {
		t.Errorf("list Next = %v, want %v", got2, want2)
	}
}

func TestDowSevenIsSunday(t *testing.T) {
	s7 := mustParse(t, "0 0 * * 7")
	s0 := mustParse(t, "0 0 * * 0")
	in := time.Date(2026, 6, 7, 12, 0, 0, 0, time.Local)
	g7, g0 := s7.Next(in), s0.Next(in)
	if !g7.Equal(g0) {
		t.Errorf("dow 7 (%v) and dow 0 (%v) should be identical (Sunday)", g7, g0)
	}
	if g7.Weekday() != time.Sunday {
		t.Errorf("expected Sunday, got %v", g7.Weekday())
	}
}

func TestNextInterval(t *testing.T) {
	s := mustParse(t, "@every 30m")
	if !s.IsInterval() {
		t.Fatal("expected interval schedule")
	}
	in := time.Date(2026, 6, 7, 10, 0, 0, 0, time.Local)
	got := s.Next(in)
	want := in.Add(30 * time.Minute)
	if !got.Equal(want) {
		t.Errorf("interval Next = %v, want %v", got, want)
	}
}

func TestStringRoundTrip(t *testing.T) {
	for _, spec := range []string{"0 9 * * 1-5", "@every 30m", "@daily"} {
		if got := mustParse(t, spec).String(); got != spec {
			t.Errorf("String() = %q, want %q", got, spec)
		}
	}
}

func TestNextNilSafe(t *testing.T) {
	var s *Schedule
	if got := s.Next(time.Now()); !got.IsZero() {
		t.Errorf("nil Schedule Next = %v, want zero", got)
	}
}

func TestNextCrossesDaylightSavingChanges(t *testing.T) {
	loc, err := time.LoadLocation("America/Los_Angeles")
	if err != nil {
		t.Skip("no zone database:", err)
	}
	cases := []struct{ spec, after, want string }{
		{"0 9 1 * *", "2026-10-31 10:00", "2026-11-01 09:00 PST"},
		{"0 9 * * *", "2026-10-31 10:00", "2026-11-01 09:00 PST"},
		{"30 14 * * 0", "2026-10-31 10:00", "2026-11-01 14:30 PST"},
		{"0 1 * * *", "2026-10-31 10:00", "2026-11-01 01:00 PDT"},
		{"0 2 * * *", "2026-03-07 10:00", "2026-03-09 02:00 PDT"},
		{"0 3 * * *", "2026-03-07 10:00", "2026-03-08 03:00 PDT"},
	}
	for _, c := range cases {
		s, err := Parse(c.spec)
		if err != nil {
			t.Fatal(err)
		}
		after, _ := time.ParseInLocation("2006-01-02 15:04", c.after, loc)
		done := make(chan time.Time, 1)
		go func() { done <- s.Next(after) }()
		select {
		case got := <-done:
			if got.Format("2006-01-02 15:04 MST") != c.want {
				t.Errorf("%s after %s = %s, want %s", c.spec, c.after, got.Format("2006-01-02 15:04 MST"), c.want)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("%s after %s: Next did not return (the fall-back spin)", c.spec, c.after)
		}
	}
}
