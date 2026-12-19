package procprotect

import (
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func TestAFailuresDetailIsNotInItsReason(t *testing.T) {
	c := apply(Control{ID: "x"}, func() error {
		return &failure{reason: "a thread could not be given the access list: Access is denied.", detail: "thread 1234"}
	})
	if c.OK || c.Reason != "a thread could not be given the access list: Access is denied." || c.Detail != "thread 1234" {
		t.Fatalf("control = %+v", c)
	}
	wrapped := apply(Control{ID: "x"}, func() error { return errors.Join(&failure{reason: "r", detail: "d"}) })
	if wrapped.Detail != "d" {
		t.Fatalf("a wrapped failure lost its detail: %+v", wrapped)
	}
}

func TestFailureReasonsAreTheSameAtEveryStart(t *testing.T) {
	files, _ := filepath.Glob("*.go")
	decimal := regexp.MustCompile(`(Errorf|errors\.New|Sprintf|reason:)[^\n]*%d`)
	checked := 0
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		src, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		checked++
		for i, line := range strings.Split(string(src), "\n") {
			if decimal.MatchString(line) && !strings.Contains(line, "detail") {
				t.Errorf("%s:%d builds a message from a number, which a control's reason must not carry (put it in the failure's detail): %s",
					name, i+1, strings.TrimSpace(line))
			}
		}
	}
	if checked < 8 {
		t.Fatalf("read only %d source files; the walk is broken", checked)
	}
}
