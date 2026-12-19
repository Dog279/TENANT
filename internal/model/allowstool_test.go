package model_test

import (
	"testing"

	"tenant/internal/model"
)

func TestProfile_AllowsTool(t *testing.T) {
	on := model.Profile{Capabilities: map[string]any{"recall": true}, OperationalContextBudget: 1000}
	if !on.AllowsTool("recall") {
		t.Error("explicit recall=true must allow even with a tiny budget")
	}
	off := model.Profile{Capabilities: map[string]any{"recall": false}, OperationalContextBudget: 1 << 20}
	if off.AllowsTool("recall") {
		t.Error("explicit recall=false must deny even with a huge budget")
	}

	big := model.Profile{OperationalContextBudget: 100000}
	if !big.AllowsTool("recall") {
		t.Errorf("a large budget should enable recall (writable=%d)", big.WritableBudget())
	}
	small := model.Profile{OperationalContextBudget: 8000}
	if small.AllowsTool("recall") {
		t.Errorf("a small budget should disable recall (writable=%d)", small.WritableBudget())
	}

	if (model.Profile{OperationalContextBudget: 1 << 20}).AllowsTool("not-a-real-gate") {
		t.Error("an unknown gate must default to deny")
	}
}
