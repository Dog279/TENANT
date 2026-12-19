package route

import "strings"

const EffortHintHigh = "high"

func EffortHintFor(sig Signal, supportsReasoning bool, currentEffort string) string {
	if !supportsReasoning || sig.Complexity != 5 {
		return ""
	}
	switch strings.ToLower(strings.TrimSpace(currentEffort)) {
	case "high", "xhigh", "max":
		return ""
	}
	return EffortHintHigh
}
