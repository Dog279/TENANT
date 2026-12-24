package tui

import "testing"

func TestReasoningLabel(t *testing.T) {
	for in, want := range map[string]string{"": "default", "low": "low"} {
		if got := reasoningLabel(in); got != want {
			t.Errorf("reasoningLabel(%q) = %q, want %q", in, got, want)
		}
	}
}
