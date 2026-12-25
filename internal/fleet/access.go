package fleet

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"tenant/internal/secrets"
)

const (
	accessFileName    = "child-access.json"
	accessAskFileName = "child-access-ask"

	AccessNobody = "nobody"
	AccessFailed = "failed"
)

type DesktopAccess struct {
	Screen  bool   `json:"screen"`
	Input   bool   `json:"input"`
	Asking  bool   `json:"asking,omitempty"`
	Problem string `json:"problem,omitempty"`
}

type ChildAccess struct {
	DesktopAccess
	At    time.Time `json:"at"`
	Asked time.Time `json:"asked"`
}

func (a DesktopAccess) cleaned() DesktopAccess {
	switch a.Problem {
	case "":
		return a
	case AccessNobody:
		return DesktopAccess{Problem: AccessNobody}
	}
	return DesktopAccess{Problem: AccessFailed}
}

func AccessPath(dir string) string { return filepath.Join(dir, accessFileName) }

func AccessAskPath(dir string) string { return filepath.Join(dir, accessAskFileName) }

func AskAccess(dir string) error {
	at := []byte(time.Now().UTC().Format(time.RFC3339) + "\n")
	if err := steady(func() error { return secrets.HandOver(AccessAskPath(dir), at) }); err != nil {
		return fmt.Errorf("fleet: ask for access: %w", err)
	}
	return nil
}

func TakeAccessAsk(dir string) (at time.Time, ok bool) {
	fi, err := os.Lstat(AccessAskPath(dir))
	if err != nil {
		return time.Time{}, false
	}
	if err := os.Remove(AccessAskPath(dir)); err != nil {
		return time.Time{}, false
	}
	return fi.ModTime(), fi.Mode().IsRegular()
}

func WriteAccess(dir string, a ChildAccess) error {
	b, err := json.MarshalIndent(a, "", "  ")
	if err != nil {
		return fmt.Errorf("fleet: child access: %w", err)
	}
	if err := writePrivate(AccessPath(dir), append(b, '\n')); err != nil {
		return fmt.Errorf("fleet: child access: %w", err)
	}
	return nil
}

func ReadAccess(dir string) (ChildAccess, error) {
	b, err := secrets.Peek(AccessPath(dir))
	if err != nil {
		return ChildAccess{}, fmt.Errorf("fleet: child access: %w", err)
	}
	if len(b) > maxChildBytes {
		return ChildAccess{}, errors.New("fleet: child access: the file is too large")
	}
	var a ChildAccess
	if err := json.Unmarshal(b, &a); err != nil {
		return ChildAccess{}, fmt.Errorf("fleet: child access: %w", err)
	}
	a.DesktopAccess = a.cleaned()
	return a, nil
}
