package agent_test

import (
	"testing"
	"time"

	"tenant/internal/agent"
)

func TestActiveRouteBudget_TracksConfigAndDefaults(t *testing.T) {
	t.Cleanup(func() { agent.SetActiveRouteBudget(0) })

	if got := agent.ActiveRouteBudget(); got != agent.DefaultActiveRouteBudget {
		t.Fatalf("unset budget = %v, want default %v", got, agent.DefaultActiveRouteBudget)
	}

	agent.SetActiveRouteBudget(2 * time.Second)
	if got := agent.ActiveRouteBudget(); got != 2*time.Second {
		t.Fatalf("configured budget = %v, want 2s", got)
	}

	for _, d := range []time.Duration{0, -1 * time.Second} {
		agent.SetActiveRouteBudget(d)
		if got := agent.ActiveRouteBudget(); got != agent.DefaultActiveRouteBudget {
			t.Fatalf("SetActiveRouteBudget(%v) = %v, want default %v", d, got, agent.DefaultActiveRouteBudget)
		}
	}
}
