package eval

import (
	"encoding/json"
	"fmt"
	"io"
	"math/rand"
	"sort"
)

const BaselineSchemaVersion = 1

const DefaultBootstrapN = 1000

type Baseline struct {
	SchemaVersion int                `json:"schema_version"`
	Subset        Subset             `json:"subset"`
	CapturedAt    string             `json:"captured_at"`
	JudgeProfile  string             `json:"judge_profile,omitempty"`
	TenantVersion string             `json:"tenant_version,omitempty"`
	TaskScores    map[string]float64 `json:"task_scores"`
	Overall       float64            `json:"overall"`
}

func NewBaseline(rep *Report, capturedAt, judgeProfile, tenantVersion string) *Baseline {
	scores := make(map[string]float64, len(rep.Results))
	for _, r := range rep.Results {
		if r.Ungraded || r.Skipped {
			continue
		}
		scores[r.TaskID] = r.Score
	}
	return &Baseline{
		SchemaVersion: BaselineSchemaVersion,
		Subset:        rep.Subset,
		CapturedAt:    capturedAt,
		JudgeProfile:  judgeProfile,
		TenantVersion: tenantVersion,
		TaskScores:    scores,
		Overall:       rep.Aggregates.Overall,
	}
}

func (b *Baseline) WriteJSON(w io.Writer) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(b)
}

func ReadBaseline(data []byte) (*Baseline, error) {
	var b Baseline
	if err := json.Unmarshal(data, &b); err != nil {
		return nil, fmt.Errorf("baseline: parse: %w", err)
	}
	if b.SchemaVersion != BaselineSchemaVersion {
		return nil, fmt.Errorf("baseline: schema version %d not supported (want %d)", b.SchemaVersion, BaselineSchemaVersion)
	}
	return &b, nil
}

type RegressionReport struct {
	Regressed   bool
	Delta       float64
	CILow       float64
	CIHigh      float64
	BootstrapN  int
	MissingIDs  []string
	NewIDs      []string
	PairedCount int
}

func CompareToBaseline(base *Baseline, current *Report, opts CompareOptions) *RegressionReport {
	n := opts.BootstrapN
	if n <= 0 {
		n = DefaultBootstrapN
	}
	rng := rand.New(rand.NewSource(opts.RandSeed))

	currentByID := make(map[string]float64, len(current.Results))
	for _, r := range current.Results {
		if r.Ungraded || r.Skipped {
			continue
		}
		currentByID[r.TaskID] = r.Score
	}

	var pairedIDs []string
	var deltas []float64
	for id, baseScore := range base.TaskScores {
		if curScore, ok := currentByID[id]; ok {
			pairedIDs = append(pairedIDs, id)
			deltas = append(deltas, curScore-baseScore)
		}
	}
	sort.Strings(pairedIDs)

	var missing, newIDs []string
	for id := range base.TaskScores {
		if _, ok := currentByID[id]; !ok {
			missing = append(missing, id)
		}
	}
	for id := range currentByID {
		if _, ok := base.TaskScores[id]; !ok {
			newIDs = append(newIDs, id)
		}
	}
	sort.Strings(missing)
	sort.Strings(newIDs)

	rep := &RegressionReport{
		BootstrapN:  n,
		MissingIDs:  missing,
		NewIDs:      newIDs,
		PairedCount: len(deltas),
	}
	if len(deltas) == 0 {
		return rep
	}

	rep.Delta = meanFloat(deltas)
	rep.CILow, rep.CIHigh = pairedBootstrap95(deltas, n, rng)
	rep.Regressed = rep.CIHigh < 0
	return rep
}

type CompareOptions struct {
	BootstrapN int
	RandSeed   int64
}

func pairedBootstrap95(deltas []float64, n int, rng *rand.Rand) (low, high float64) {
	if len(deltas) == 0 || n <= 0 {
		return 0, 0
	}
	means := make([]float64, n)
	k := len(deltas)
	for i := 0; i < n; i++ {
		var sum float64
		for j := 0; j < k; j++ {
			sum += deltas[rng.Intn(k)]
		}
		means[i] = sum / float64(k)
	}
	sort.Float64s(means)
	lowIdx := int(float64(n) * 0.025)
	highIdx := int(float64(n) * 0.975)
	if highIdx >= n {
		highIdx = n - 1
	}
	return means[lowIdx], means[highIdx]
}

func meanFloat(xs []float64) float64 {
	if len(xs) == 0 {
		return 0
	}
	var s float64
	for _, x := range xs {
		s += x
	}
	return s / float64(len(xs))
}
