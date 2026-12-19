package main

import (
	"errors"
	"flag"
	"fmt"
	"testing"
)

func TestHelpInsteadOfAUsageError(t *testing.T) {
	usage := errors.New("unknown subcommand \"--help\"")
	for _, tc := range []struct {
		err  error
		args []string
		want bool
	}{
		{usage, []string{"--help"}, true},
		{usage, []string{"-h"}, true},
		{usage, []string{"-help", "x"}, true},
		{fmt.Errorf("wrapped: %w", flag.ErrHelp), []string{"--help"}, false},
		{usage, []string{"list", "--help"}, false},
		{usage, nil, false},
		{nil, []string{"--help"}, false},
	} {
		if got := helpInstead(tc.err, tc.args); got != tc.want {
			t.Errorf("helpInstead(%v, %q) = %v, want %v", tc.err, tc.args, got, tc.want)
		}
	}
}
