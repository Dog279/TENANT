package config

import (
	"encoding/json"
	"testing"
	"time"
)

func TestImprove_SwitchesBudgetAndApproval(t *testing.T) {
	for _, tc := range []struct {
		json                      string
		quality, improvement, own bool
		atOnce                    int
		limit                     time.Duration
		badLimit                  bool
	}{
		{json: `{}`, quality: true, improvement: true, own: true, atOnce: 4},
		{json: `{"quality":true,"improvement":true,"approval":"allow","at_once":1}`, quality: true, improvement: true, own: true, atOnce: 1},
		{json: `{"quality":false,"time_limit":"6h"}`, improvement: true, own: true, atOnce: 4, limit: 6 * time.Hour},
		{json: `{"improvement":false,"approval":"ask","at_once":3}`, quality: true, atOnce: 3},
		{json: `{"approval":"later","at_once":9,"time_limit":"6 hours"}`, quality: true, improvement: true, atOnce: 4, badLimit: true},
		{json: `{"at_once":-1,"time_limit":"0s"}`, quality: true, improvement: true, own: true, atOnce: 4, badLimit: true},
	} {
		var i Improve
		if err := json.Unmarshal([]byte(tc.json), &i); err != nil {
			t.Fatal(err)
		}
		limit, err := i.NightLimit()
		if i.QualityOn() != tc.quality || i.ImprovementOn() != tc.improvement || i.KeptGoesLive() != tc.own || i.RunsAtOnce() != tc.atOnce || limit != tc.limit || (err != nil) != tc.badLimit {
			t.Errorf("%s: quality %v, improvement %v, goes live %v, at once %d, limit %s, %v", tc.json, i.QualityOn(), i.ImprovementOn(), i.KeptGoesLive(), i.RunsAtOnce(), limit, err)
		}
	}
}
