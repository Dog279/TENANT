package fleet

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestTheAccessMarkerIsTakenOnce(t *testing.T) {
	dir := t.TempDir()
	marker := AccessAskPath(dir)
	gone := func(what string) {
		t.Helper()
		if _, err := os.Lstat(marker); !os.IsNotExist(err) {
			t.Errorf("%s is still there: %v", what, err)
		}
	}
	if _, ok := TakeAccessAsk(dir); ok {
		t.Error("a request nobody made was taken")
	}
	if err := AskAccess(dir); err != nil {
		t.Fatal(err)
	}
	if at, ok := TakeAccessAsk(dir); !ok || time.Since(at).Abs() > time.Minute {
		t.Errorf("a new request = %v, %v", at, ok)
	}
	gone("a taken request")
	if at, ok := TakeAccessAsk(dir); ok || !at.IsZero() {
		t.Errorf("a request taken twice = %v, %v", at, ok)
	}

	if err := AskAccess(dir); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-3 * time.Hour).Truncate(time.Second)
	if err := os.Chtimes(marker, old, old); err != nil {
		t.Fatal(err)
	}
	if at, ok := TakeAccessAsk(dir); !ok || !at.Equal(old) {
		t.Errorf("a request made at %v = %v, %v", old, at, ok)
	}

	if err := os.MkdirAll(filepath.Join(marker, "full"), 0o700); err != nil {
		t.Fatal(err)
	}
	if at, ok := TakeAccessAsk(dir); ok || !at.IsZero() {
		t.Errorf("a folder that cannot be removed = %v, %v", at, ok)
	}
	if err := os.RemoveAll(marker); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(marker, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, ok := TakeAccessAsk(dir); ok {
		t.Error("an empty folder was taken as a request")
	}
}

func TestAnAccessRequestTakenAtOnceIsNoFailure(t *testing.T) {
	dir := t.TempDir()
	stop, done := make(chan struct{}), make(chan int)
	go func() {
		taken := 0
		for {
			if _, ok := TakeAccessAsk(dir); ok {
				taken++
			}
			select {
			case <-stop:
				done <- taken
				return
			default:
			}
		}
	}()
	const asks = 100
	for i := range asks {
		if err := AskAccess(dir); err != nil {
			t.Errorf("request %d: %v", i, err)
		}
	}
	close(stop)
	if taken := <-done; taken == 0 || taken > asks {
		t.Errorf("%d of %d requests were taken", taken, asks)
	}
}

func TestALinkIsNoAccessRequest(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(t.TempDir(), "target")
	if err := os.WriteFile(target, []byte("kept"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, AccessAskPath(dir)); err != nil {
		if runtime.GOOS == "windows" {
			t.Skipf("this Windows makes no symbolic links: %v", err)
		}
		t.Fatal(err)
	}
	if _, ok := TakeAccessAsk(dir); ok {
		t.Error("a symbolic link was taken as a request")
	}
	if _, err := os.Lstat(AccessAskPath(dir)); !os.IsNotExist(err) {
		t.Errorf("the link is still there: %v", err)
	}
	if b, err := os.ReadFile(target); err != nil || string(b) != "kept" {
		t.Errorf("the link's target = %q, %v", b, err)
	}
}

func TestChildAccessIsReadBackClean(t *testing.T) {
	dir := t.TempDir()
	if _, err := ReadAccess(dir); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("no file = %v", err)
	}
	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	for _, want := range []ChildAccess{
		{DesktopAccess: DesktopAccess{Screen: true, Asking: true}, At: at, Asked: at.Add(-time.Minute)},
		{DesktopAccess: DesktopAccess{Screen: true, Input: true}, At: at},
		{DesktopAccess: DesktopAccess{Problem: AccessNobody}, At: at},
		{DesktopAccess: DesktopAccess{Problem: AccessFailed}, At: at},
	} {
		if err := WriteAccess(dir, want); err != nil {
			t.Fatal(err)
		}
		if got, err := ReadAccess(dir); err != nil || got != want {
			t.Errorf("read back %+v, %v; want %+v", got, err, want)
		}
	}

	write := func(text string) {
		t.Helper()
		if err := os.WriteFile(AccessPath(dir), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(`{"screen":true,"input":true,"asking":true,"problem":"run this","at":"2026-01-02T03:04:05Z"}`)
	if got, err := ReadAccess(dir); err != nil || got != (ChildAccess{DesktopAccess: DesktopAccess{Problem: AccessFailed}, At: at}) {
		t.Errorf("an unknown problem = %+v, %v", got, err)
	}
	write(`{"screen":true,"input":7}`)
	if got, err := ReadAccess(dir); err == nil || got != (ChildAccess{}) {
		t.Errorf("a file that is not an access state = %+v, %v", got, err)
	}
	write(`{"screen":true}` + strings.Repeat(" ", maxChildBytes))
	if got, err := ReadAccess(dir); err == nil || got != (ChildAccess{}) {
		t.Errorf("a file over the limit = %+v, %v", got, err)
	}
}
