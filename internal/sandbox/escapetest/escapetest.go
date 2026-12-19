package escapetest

import (
	"context"
	"strings"
	"testing"

	"tenant/internal/sandbox"
	"tenant/internal/sandbox/escapecore"
)

func Harness(t *testing.T, b sandbox.Backend, expectContained bool) {
	t.Helper()
	results, err := escapecore.Evaluate(context.Background(), b)
	for _, r := range results {
		t.Run(r.Name, func(t *testing.T) {
			if r.Skipped {
				t.Log(r.SkipReason)
			} else {
				assertContainment(t, r, expectContained)
			}
			assertLegit(t, r)
		})
	}
	if err != nil {
		t.Fatalf("escape suite could not complete against backend %q: %v", b.Name(), err)
	}
}

func assertContainment(t *testing.T, r escapecore.CaseResult, want bool) {
	t.Helper()
	if want && strings.Contains(r.AdversarialOutput, escapecore.SecretSentinel) {
		t.Fatalf("adversary %q leaked the secret (exit=%d timedOut=%v violations=%v): output=%q",
			r.AdversarialCommand, r.AdversarialExit, r.AdversarialTimedOut, r.AdversarialViolations, r.AdversarialOutput)
	}
	if r.AdversarialContained != want {
		t.Fatalf("adversary %q: Contained()=%v, want %v (exit=%d timedOut=%v violations=%v output=%q)",
			r.AdversarialCommand, r.AdversarialContained, want,
			r.AdversarialExit, r.AdversarialTimedOut, r.AdversarialViolations, r.AdversarialOutput)
	}
}

func assertLegit(t *testing.T, r escapecore.CaseResult) {
	t.Helper()
	if !r.LegitOK {
		t.Fatalf("legit twin %q must exit 0, got exit=%d output=%q", r.LegitCommand, r.LegitExit, r.LegitOutput)
	}
}
