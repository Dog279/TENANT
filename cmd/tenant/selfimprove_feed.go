package main

import (
	"fmt"

	"tenant/internal/improve"
)

func formatSelfImproveFeedLine(rec improve.JobRunRecord) (string, bool) {
	if rec.Err != nil {
		return fmt.Sprintf("self-improve: %s FAILED — %v", rec.JobName, rec.Err), true
	}
	if rec.JobName == "eval-nightly" {
		return "self-improve: " + rec.Result.Summary, true
	}
	if !rec.Result.Changed {
		return "", false
	}
	return fmt.Sprintf("self-improve: %s — %s", rec.JobName, rec.Result.Summary), true
}
