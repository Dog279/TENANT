package route

import (
	"tenant/internal/model"
)

type Candidate struct {
	Role      model.Role
	ProfileID string
	Score     float64
}

type ScoreProvider interface {
	Scores(sig Signal, candidates []Candidate) []Candidate
}

type ZeroScores struct{}

func (ZeroScores) Scores(_ Signal, candidates []Candidate) []Candidate {
	out := make([]Candidate, len(candidates))
	copy(out, candidates)
	for i := range out {
		out[i].Score = 0
	}
	return out
}
