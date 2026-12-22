//go:build unix

package fsperm

import (
	"os"
	"path/filepath"
	"testing"
)

func TestRepairTreeSkipsEntriesSwappedForSymlinksMidWalk(t *testing.T) {
	root := filepath.Join(t.TempDir(), "data")
	mustMkdir(t, filepath.Join(root, "sub"), 0o777)
	mustChmod(t, root, 0o777)
	mustWrite(t, filepath.Join(root, "report.md"), 0o666)
	mustWrite(t, filepath.Join(root, "sub", "notes.md"), 0o666)

	outside := t.TempDir()
	targetFile := filepath.Join(outside, "victim.txt")
	mustWrite(t, targetFile, 0o666)
	targetDir := filepath.Join(outside, "victim-dir")
	mustMkdir(t, targetDir, 0o777)

	swaps := map[string]string{"report.md": targetFile, "sub": targetDir}
	beforeRepairOpen = func(dir, name string) {
		target, ok := swaps[name]
		if !ok || dir != root {
			return
		}
		entry := filepath.Join(dir, name)
		if err := os.RemoveAll(entry); err != nil {
			t.Errorf("swap %s: %v", entry, err)
		}
		if err := os.Symlink(target, entry); err != nil {
			t.Errorf("swap %s: %v", entry, err)
		}
	}
	t.Cleanup(func() { beforeRepairOpen = nil })

	fixed, err := RepairTree(root)
	assertMode(t, targetFile, 0o666)
	assertMode(t, targetDir, 0o777)
	if err != nil {
		t.Fatal(err)
	}
	if fixed != 1 {
		t.Errorf("fixed = %d, want 1 (only the root; both entries were swapped away)", fixed)
	}
	assertAtMost(t, root, PrivateDirMode)
}

func TestRepairTreeKeepsAFolderSwappedInForAFileUsable(t *testing.T) {
	for _, mode := range []os.FileMode{0o666, 0o044} {
		root := filepath.Join(t.TempDir(), "data")
		mustMkdir(t, root, 0o700)
		entry := filepath.Join(root, "report.md")
		mustWrite(t, entry, mode)
		others := []string{filepath.Join(root, "a.md"), filepath.Join(root, "b.md"), filepath.Join(root, "y.md"), filepath.Join(root, "z.md")}
		for _, p := range others {
			mustWrite(t, p, 0o666)
		}
		beforeRepairOpen = func(_, name string) {
			if name != "report.md" {
				return
			}
			if err := os.Remove(entry); err != nil {
				t.Error(err)
			}
			mustMkdir(t, entry, 0o755)
		}
		t.Cleanup(func() { beforeRepairOpen = nil })

		fixed, err := RepairTree(root)
		if err != nil || fixed != len(others) {
			t.Errorf("a file of mode %04o swapped: RepairTree = %d, %v; want the %d other files fixed", mode, fixed, err, len(others))
		}
		assertMode(t, entry, 0o700)
		for _, p := range others {
			assertMode(t, p, 0o600)
		}
	}
}

func TestRepairSkipsPathSwappedForSymlinkAfterAudit(t *testing.T) {
	dir := t.TempDir()
	mustChmod(t, dir, 0o777)
	path := filepath.Join(dir, "episodes.db")
	mustWrite(t, path, 0o666)
	victim := filepath.Join(t.TempDir(), "victim-dir")
	mustMkdir(t, victim, 0o755)

	issue, err := Audit(path)
	if err != nil || issue == nil {
		t.Fatalf("Audit = %+v, %v; want an issue for the loose file", issue, err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(victim, path); err != nil {
		t.Fatal(err)
	}

	changed, err := Repair(path)
	if err != nil || changed {
		t.Fatalf("Repair = %v, %v; want the swapped-in symlink skipped", changed, err)
	}
	assertMode(t, victim, 0o755)
}

func TestRepairTreeAppliesThePolicyOfWhatItOpened(t *testing.T) {
	root := filepath.Join(t.TempDir(), "data")
	mustMkdir(t, filepath.Join(root, "nested"), 0o775)
	mustChmod(t, root, 0o775)
	mustWrite(t, filepath.Join(root, "nested", "log.jsonl"), 0o664)

	fixed, err := RepairTree(root)
	if err != nil {
		t.Fatal(err)
	}
	if fixed != 3 {
		t.Errorf("fixed = %d, want 3", fixed)
	}
	assertMode(t, root, 0o700)
	assertMode(t, filepath.Join(root, "nested"), 0o700)
	assertMode(t, filepath.Join(root, "nested", "log.jsonl"), 0o600)
}

func mustMkdir(t *testing.T, path string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(path, 0o700); err != nil {
		t.Fatal(err)
	}
	mustChmod(t, path, mode)
}

func mustWrite(t *testing.T, path string, mode os.FileMode) {
	t.Helper()
	if err := os.WriteFile(path, []byte("data"), 0o600); err != nil {
		t.Fatal(err)
	}
	mustChmod(t, path, mode)
}

func mustChmod(t *testing.T, path string, mode os.FileMode) {
	t.Helper()
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
}

func assertMode(t *testing.T, path string, want os.FileMode) {
	t.Helper()
	info, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != want {
		t.Errorf("%s mode = %04o, want %04o", path, got, want)
	}
}
