package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"

	"tenant/internal/eval"
	"tenant/internal/improve"
	"tenant/internal/memory/soul"
)

var _ improve.SoulScorer = evalSoulScorer{}

type evalSoulScorer struct {
	c            *commonFlags
	pf           *pluginFlags
	jOpts        qualityOpts
	baselinePath string
	log          *slog.Logger
}

func (s evalSoulScorer) Score(ctx context.Context, candidate *soul.Soul) (bool, float64, error) {
	data, err := os.ReadFile(s.baselinePath)
	if err != nil {
		return false, 0, fmt.Errorf("no fitness baseline at %s (capture one first): %w", s.baselinePath, err)
	}
	base, err := eval.ReadBaseline(data)
	if err != nil {
		return false, 0, fmt.Errorf("parse fitness baseline: %w", err)
	}
	rep, err := runEvalToReportWithSoul(ctx, s.c, s.pf, eval.SubsetFitness, s.jOpts, candidate, nil, nil)
	if err != nil {
		return false, 0, fmt.Errorf("run fitness with candidate soul: %w", err)
	}
	rr := eval.CompareToBaseline(base, rep, eval.CompareOptions{})
	return rr.Regressed, rr.Delta, nil
}
