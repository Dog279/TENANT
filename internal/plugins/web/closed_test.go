package web

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func TestTheProfileFolderAndControlPortAreTheCallers(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the stand-in browser is a shell script")
	}
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip(err)
	}
	base := t.TempDir()
	profile, args, program := filepath.Join(base, "profile"), filepath.Join(base, "args"), filepath.Join(base, "chrome")
	if err := os.WriteFile(program, []byte("#!/bin/sh\nprintf '%s\\n' \"$@\" > '"+args+"'\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(profile, "Default"), 0o700); err != nil {
		t.Fatal(err)
	}
	s, err := NewSession(Config{ChromePath: program, Closed: func() (string, int, error) { return profile, 47700, nil }})
	if err == nil {
		_ = s.Close()
		t.Fatal("a script passed for a browser")
	}
	got, err := os.ReadFile(args)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(string(got), "\n")
	for _, want := range []string{"--user-data-dir=" + profile, "--remote-debugging-port=47700"} {
		if !slices.Contains(lines, want) {
			t.Errorf("the browser was started without %s: %q", want, lines)
		}
	}
	if _, err := os.Stat(profile); !os.IsNotExist(err) {
		t.Errorf("the profile folder is still there: %v", err)
	}
}

func TestNoBrowserWithoutItsFolderAndPort(t *testing.T) {
	program := filepath.Join(t.TempDir(), "chrome")
	if err := os.WriteFile(program, nil, 0o700); err != nil {
		t.Fatal(err)
	}
	_, err := NewSession(Config{ChromePath: program, Closed: func() (string, int, error) { return "", 0, context.Canceled }})
	if err == nil || !strings.Contains(err.Error(), context.Canceled.Error()) {
		t.Errorf("the browser started: %v", err)
	}
}
