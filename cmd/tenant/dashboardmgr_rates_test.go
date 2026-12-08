package main

import (
	"os"
	"path/filepath"
	"testing"
)

// The Overview's cost estimate uses the rates config.json names now: a
// change to the file is read by the next page, and no file or no rate is no
// estimate.
func TestTokenRatesFollowConfig(t *testing.T) {
	dir := t.TempDir()
	rates := tokenRates(dir)
	if in, out := rates(); in != 0 || out != 0 {
		t.Fatalf("no config.json: rates %v, %v; want none", in, out)
	}
	write := func(body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, "config.json"), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(`{"budgets": {"input_cost_per_million_usd": 3, "output_cost_per_million_usd": 15}}`)
	if in, out := rates(); in != 3 || out != 15 {
		t.Errorf("rates %v, %v; want 3, 15", in, out)
	}
	write(`{"budgets": {"max_tokens_per_run": 1000}}`)
	if in, out := rates(); in != 0 || out != 0 {
		t.Errorf("budgets with no rate: %v, %v; want none", in, out)
	}
}
