package agent

import "testing"

func TestHysteresis_SchmittSemantics(t *testing.T) {
	h := newCompactionHysteresis()
	steps := []struct {
		frac float64
		want bool
		why  string
	}{
		{0.50, false, "below high, never armed → no compaction"},
		{0.69, false, "just under high → still no"},
		{0.70, true, "reaches high → arm + recommend"},
		{0.60, true, "in the (low,high) band while armed → stay armed (suppress re-eval thrash)"},
		{0.41, true, "just above low → still armed"},
		{0.40, false, "reaches low → disarm"},
		{0.55, false, "in-band but disarmed → no (needs a fresh high crossing)"},
		{0.70, true, "crosses high again → re-arm"},
		{0.10, false, "well below low → disarm"},
	}
	for i, s := range steps {
		if got := h.shouldCompact(s.frac); got != s.want {
			t.Errorf("step %d frac=%.2f: shouldCompact=%v want %v (%s)", i, s.frac, got, s.want, s.why)
		}
	}
}

func TestHysteresis_FewerReTriggersThanSingleLine(t *testing.T) {
	trace := []float64{
		0.55, 0.62, 0.68, 0.72,
		0.26, 0.34, 0.45, 0.58, 0.66, 0.71,
		0.26, 0.38, 0.52, 0.63, 0.69, 0.74,
		0.26, 0.40, 0.61,
	}

	singleLine := 0
	for _, f := range trace {
		if f > 0.60 {
			singleLine++
		}
	}

	h := newCompactionHysteresis()
	hyst := 0
	for _, f := range trace {
		if h.shouldCompact(f) {
			hyst++
		}
	}

	if hyst >= singleLine {
		t.Errorf("hysteresis fired %d times, single-line %d — hysteresis must fire FEWER", hyst, singleLine)
	}
	if hyst != 3 {
		t.Errorf("expected exactly 3 fires (one per high crossing), got %d", hyst)
	}
	t.Logf("re-triggers: single-line=%d, hysteresis=%d", singleLine, hyst)
}

func TestHysteresis_SuccessfulCompactionDisarms(t *testing.T) {
	h := newCompactionHysteresis()
	if !h.shouldCompact(1.00) {
		t.Fatal("a full working tier must fire")
	}
	if h.shouldCompact(0.26) {
		t.Error("after compaction drops the working tier to 0.26 of slot, the trigger must DISARM (not stick)")
	}
	if h.shouldCompact(0.65) {
		t.Error("a disarmed trigger must not re-fire in the band — needs a fresh high crossing")
	}
}

func TestHysteresis_RetriesWhileHigh(t *testing.T) {
	h := newCompactionHysteresis()
	if !h.shouldCompact(0.95) {
		t.Fatal("must arm + fire at 0.95")
	}
	for i := 0; i < 3; i++ {
		if !h.shouldCompact(0.92) {
			t.Errorf("retry %d: must STAY armed and keep recommending while working is still high", i)
		}
	}
}
