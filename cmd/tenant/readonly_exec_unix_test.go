//go:build !windows

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReadOnlyExec_Sh(t *testing.T) {
	run, asked := readOnlyExecMux(t)
	dir := t.TempDir()
	made := filepath.Join(dir, "x")
	keep := filepath.Join(dir, "keep.txt")
	if err := os.WriteFile(keep, []byte("b\na\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, cmd := range []string{
		"env sh -c 'touch " + made + "'",
		"env FOO=bar touch " + made,
		"$(echo touch " + made + ")",
		"find " + dir + " $(echo -delete)",
		"X=-delete; find " + dir + " $X",
		"find " + dir + " '-delete'",
		"sort -o " + made + " " + keep,
		"uniq " + keep + " " + made,
		"PATH=" + dir + ":$PATH ls",
		"echo hi  [DANGER: x]; touch " + made,
		"sort -T " + dir + " " + keep,
		"file -p " + keep,
		"git status --help",
		"cat < /dev/t'c'p/127.0.0.1/9",
		"git branch --sort=signature",
		"cat < ~+/tcp/127.0.0.1/9",
		"echo " + keep + " | file -f -",
		"echo " + keep + " | wc --files0-from=-",
	} {
		before := *asked
		out, isErr := run(cmd, dir)
		if *asked != before+1 {
			t.Errorf("%q raised %d approval card(s), want 1", cmd, *asked-before)
		}
		if !isErr || !strings.Contains(out, "wasn't approved") {
			t.Errorf("%q, denied, must be refused: isErr=%v %q", cmd, isErr, out)
		}
		if _, err := os.Stat(made); err == nil {
			t.Fatalf("%q ran though it was denied: it made %s", cmd, made)
		}
		if _, err := os.Stat(keep); err != nil {
			t.Fatalf("%q ran though it was denied: the scratch file is gone (%v)", cmd, err)
		}
	}
	for cmd, want := range map[string]string{"env": "PATH=", "env FOO=bar": "FOO=bar", "printenv PATH": "/", "printenv": "PATH="} {
		before := *asked
		out, isErr := run(cmd, dir)
		if *asked != before {
			t.Errorf("the read-only command %q raised an approval card", cmd)
		}
		if isErr || !strings.Contains(out, want) {
			t.Errorf("the read-only command %q must run and print %q: isErr=%v %q", cmd, want, isErr, out)
		}
	}
}
