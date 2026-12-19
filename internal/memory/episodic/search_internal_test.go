package episodic

import "testing"

func TestIsCorruptionError(t *testing.T) {
	for _, in := range []string{
		"database disk image is malformed",
		"episodic: vec scan: database disk image is malformed (11)",
		"file is not a database",
		"SQLITE_CORRUPT",
		"some wrapper: SQLITE_NOTADB: file unrecognized",
	} {
		if !isCorruptionError(stringErr(in)) {
			t.Errorf("isCorruptionError(%q) = false, want true", in)
		}
	}
	if isCorruptionError(nil) {
		t.Error("isCorruptionError(nil) = true, want false")
	}
	for _, in := range []string{
		"context canceled",
		"sql: no rows in result set",
		"connection refused",
		"syntax error near \"WHERE\"",
	} {
		if isCorruptionError(stringErr(in)) {
			t.Errorf("isCorruptionError(%q) = true, want false", in)
		}
	}
}

type stringErr string

func (s stringErr) Error() string { return string(s) }
