//go:build windows

package sandbox

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

func TestSpecForDenyRoots_ShortName(t *testing.T) {
	b := Container(ContainerOptions{})
	base := t.TempDir()
	deny := filepath.Join(base, "has-a-long-enough-name-for-8dot3")
	if err := os.MkdirAll(deny, 0o755); err != nil {
		t.Fatal(err)
	}
	short := shortPath(t, deny)
	if short == deny {
		t.Skip("8.3 short names are disabled on this volume; nothing to test")
	}

	if _, err := b.specFor(Command{Shell: "echo hi"}, Policy{WorkDir: short, DenyRoots: []string{short}}); err == nil {
		t.Error("a work dir equal to a deny root (named by its 8.3 short name) must fail closed")
	}
}

func TestContainerMount_RejectsJunction(t *testing.T) {
	base := t.TempDir()
	target := filepath.Join(base, "target")
	link := filepath.Join(base, "link")
	if err := os.MkdirAll(filepath.Join(target, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", link, target).CombinedOutput(); err != nil {
		t.Skipf("mklink /J failed (%v): %s", err, out)
	}
	t.Cleanup(func() { os.Remove(link) })
	for _, p := range []string{link, filepath.Join(link, "sub"), filepath.Join(link, "sub", "not-yet-created")} {
		if _, err := containerMount(p, false); err == nil || !strings.Contains(err.Error(), "junction") {
			t.Errorf("containerMount(%q) = %v, want a junction refusal", p, err)
		}
	}
	if _, err := containerMount(target, false); err != nil {
		t.Errorf("the junction's target must be accepted: %v", err)
	}
}

func TestContainerMount_RejectsNameConfusions(t *testing.T) {
	for p, want := range map[string]string{
		`\\server\share\x`:       "UNC",
		`\\?\C:\x`:               "UNC",
		`\\.\pipe\docker_engine`: "UNC",
		`C:\x\file.txt:stream`:   "alternate data stream",
		`C:\Users\x.\y`:          "trailing dot or space",
		`C:\Users\x \y`:          "trailing dot or space",
		`C:\Users\y\leaf.`:       "trailing dot or space",
	} {
		_, err := containerMount(p, false)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("containerMount(%q) = %v, want a %q refusal", p, err, want)
		}
	}
}

func TestContainerMount_ExpandsShortName(t *testing.T) {
	base := t.TempDir()
	long := filepath.Join(base, "a-long-enough-directory-name")
	if err := os.MkdirAll(long, 0o755); err != nil {
		t.Fatal(err)
	}
	short := shortPath(t, long)
	if strings.EqualFold(short, long) {
		t.Skip("8.3 short names are disabled on this volume")
	}
	m, err := containerMount(short, false)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.EqualFold(m.host, longPathWindows(long)) || strings.Contains(m.host, "~") {
		t.Errorf("mount source %q, want the long form of %q", m.host, long)
	}
	m, err = containerMount(filepath.Join(short, "new-leaf"), false)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(m.host, "~") || !strings.HasSuffix(m.host, `\new-leaf`) {
		t.Errorf("mount source %q, want the long parent plus new-leaf", m.host)
	}
}

func shortPath(t *testing.T, p string) string {
	t.Helper()
	long, err := windows.UTF16PtrFromString(p)
	if err != nil {
		t.Fatal(err)
	}
	buf := make([]uint16, 512)
	n, err := windows.GetShortPathName(long, &buf[0], uint32(len(buf)))
	if err != nil || n == 0 || int(n) > len(buf) {
		return p
	}
	return windows.UTF16ToString(buf[:n])
}

func TestWSLExePath_IsTheSystemBinary(t *testing.T) {
	sysDir, err := windows.GetSystemDirectory()
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(sysDir, "wsl.exe")

	planted := t.TempDir()
	if err := os.WriteFile(filepath.Join(planted, "wsl.exe"), []byte("not wsl"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", planted+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("SystemRoot", planted)

	got, err := wslExePath()
	if err != nil {
		t.Fatal(err)
	}
	if !filepath.IsAbs(got) || !strings.EqualFold(got, want) {
		t.Fatalf("wslExePath() = %q, want %q", got, want)
	}
}
