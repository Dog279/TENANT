package route

import (
	"errors"
	"fmt"
	"strings"
)

const (
	ExportWeightGold    = 3.0
	ExportWeightDerived = 1.0

	ExportSourceGold    = "gold"
	ExportSourceDerived = "derived"

	ExportLabelSmall = "small model"
	ExportLabelBig   = "big model"
)

type TrainingRow struct {
	Text       string  `json:"text"`
	Label      string  `json:"label"`
	Weight     float64 `json:"weight"`
	Source     string  `json:"source"`
	DecisionID string  `json:"decision_id,omitempty"`
	PromptHash string  `json:"prompt_hash,omitempty"`
}

type ExportJoin struct {
	Decision Decision
	Prompt   string
	Outcome  string
	Applied  bool
}

var ErrExportSkip = errors.New("route: export: no training row for decision")

func DeriveRow(j ExportJoin) (TrainingRow, error) {
	d := j.Decision
	if strings.TrimSpace(j.Prompt) == "" {
		return TrainingRow{}, fmt.Errorf("%w: prompt text unavailable", ErrExportSkip)
	}
	if d.Status != StatusOK || d.Label == "" || d.Domain == "" {
		return TrainingRow{}, fmt.Errorf("%w: no parsed classifier signal", ErrExportSkip)
	}

	label, weight, source, err := deriveLabel(d, j.Outcome, j.Applied)
	if err != nil {
		return TrainingRow{}, err
	}
	return TrainingRow{
		Text:       FormatTrainingText(j.Prompt, d.Signal(), label),
		Label:      label,
		Weight:     weight,
		Source:     source,
		DecisionID: d.ID,
		PromptHash: d.PromptHash,
	}, nil
}

func deriveLabel(d Decision, outcome string, applied bool) (string, float64, string, error) {
	if d.PolicyReason == string(ReasonOperatorBig) || d.OperatorConfirmed {
		return ExportLabelBig, ExportWeightGold, ExportSourceGold, nil
	}

	ranBig := applied && d.SelectedTier == TierBig
	failed := strings.TrimSpace(outcome) == TurnOutcomeError
	switch {
	case !ranBig && !failed:
		return ExportLabelSmall, ExportWeightDerived, ExportSourceDerived, nil
	case !ranBig && failed:
		return ExportLabelBig, ExportWeightDerived, ExportSourceDerived, nil
	case ranBig && !failed:
		return ExportLabelBig, ExportWeightDerived, ExportSourceDerived, nil
	default:
		return "", 0, "", fmt.Errorf("%w: failed big turn labels neither tier", ErrExportSkip)
	}
}

func FormatTrainingText(prompt string, sig Signal, label string) string {
	justification := sig.Justification
	if strings.TrimSpace(justification) == "" {
		justification = "outcome-derived label"
	}
	return fmt.Sprintf("Task: %s\nAnalysis: Domain: %s | Complexity: %d | Math: %s | Code: %s | Route: %s | Justification: %s",
		prompt, sig.Domain, sig.Complexity, exportFlag(sig.Math), exportFlag(sig.Code), label, justification)
}

func exportFlag(v bool) string {
	if v {
		return "True"
	}
	return "False"
}
