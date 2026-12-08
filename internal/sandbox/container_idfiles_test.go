package sandbox

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestSplitIDFiles(t *testing.T) {
	check := "work=ok\n0 0 4294967295\n7.0.0-48-generic\n"
	gids := "         0       1002          1\n         1     165536      65536\n"
	whole := check + idFilesPasswdMarker + "\n" + fakeImagePasswd + idFilesGroupMarker + "\n" + fakeImageGroup + idFilesGIDMapMarker + "\n" + gids
	for name, out := range map[string]string{"lf": whole, "crlf": strings.ReplaceAll(whole, "\n", "\r\n")} {
		gotCheck, passwd, group, gidMap := splitIDFiles(out)
		if gotCheck != check || passwd != fakeImagePasswd || group != fakeImageGroup || gidMap != gids {
			t.Errorf("%s: split into\ncheck %q\npasswd %q\ngroup %q\ngid map %q", name, gotCheck, passwd, group, gidMap)
		}
	}
	// A check that was not asked for the files has none, and loses nothing.
	if gotCheck, passwd, group, gidMap := splitIDFiles(check); gotCheck != check || passwd != "" || group != "" || gidMap != "" {
		t.Errorf("output with no markers split into %q, %q, %q, %q", gotCheck, passwd, group, gidMap)
	}
	// The check's own lines are still read from what is left.
	c, err := parseContainerCheck(check)
	if err != nil || c.kernel != "7.0.0-48-generic" || c.userns {
		t.Errorf("the check's part does not parse: %+v, %v", c, err)
	}
}

func TestSandboxIDFiles(t *testing.T) {
	p, g, err := sandboxIDFiles(fakeImagePasswd, fakeImageGroup, runIdentity{user: "1000:1001"})
	if err != nil {
		t.Fatalf("sandboxIDFiles: %v", err)
	}
	// The sandbox account has the run user's numbers, and the image's own
	// accounts under those numbers ("games", "users") are gone: one name each.
	wantPasswd := "root:x:0:0:root:/root:/bin/bash\n" +
		"nobody:x:65534:65534:nobody:/nonexistent:/usr/sbin/nologin\n" +
		"sandbox:x:1000:1001::/home/sandbox:/bin/bash\n"
	wantGroup := "root:x:0:\nnogroup:x:65534:\nsandbox:x:1001:\n"
	if string(p) != wantPasswd {
		t.Errorf("passwd:\n%s\nwant:\n%s", p, wantPasswd)
	}
	if string(g) != wantGroup {
		t.Errorf("group:\n%s\nwant:\n%s", g, wantGroup)
	}

	// Root has no files as a run user: "0:0" is not one.
	if _, _, err := sandboxIDFiles(fakeImagePasswd, fakeImageGroup, runIdentity{user: "0:0"}); err == nil {
		t.Error("id files were made for root as a plain run user")
	}
	// The mapped uid 0 of a rootless engine is the one exception, with its
	// evidence. It is "sandbox" too, and the image's "root" lines are gone, so
	// uid 0 has that one name.
	root := proveMappedRoot([]idMapRow{{0, 1000, 1}, {1, 165536, 65536}}, []idMapRow{{0, 1001, 1}, {1, 165536, 65536}}, 1000, 1001)
	if root == nil {
		t.Fatal("no mapped root from a rootless engine's maps")
	}
	p, g, err = sandboxIDFiles(fakeImagePasswd, fakeImageGroup, runIdentity{root: root})
	if err != nil {
		t.Fatalf("sandboxIDFiles for the mapped root: %v", err)
	}
	if want := "games:x:1000:60:games:/usr/games:/usr/sbin/nologin\n" +
		"nobody:x:65534:65534:nobody:/nonexistent:/usr/sbin/nologin\n" +
		"sandbox:x:0:0::/home/sandbox:/bin/bash\n"; string(p) != want {
		t.Errorf("passwd for the mapped root:\n%s\nwant:\n%s", p, want)
	}
	if want := "users:x:1001:\nnogroup:x:65534:\nsandbox:x:0:\n"; string(g) != want {
		t.Errorf("group for the mapped root:\n%s\nwant:\n%s", g, want)
	}
	if _, _, err := sandboxIDFiles(fakeImagePasswd, fakeImageGroup, runIdentity{user: "1000:1001", root: root}); err == nil {
		t.Error("a mapped root beside another run user was accepted")
	}

	big := fakeImagePasswd + strings.Repeat("u:x:5:5::/:/bin/sh\n", maxIDFileBytes/19+1)
	for name, tc := range map[string]struct{ passwd, group string }{
		"no sandbox account":       {"root:x:0:0:root:/root:/bin/bash\n", fakeImageGroup},
		"no sandbox group":         {fakeImagePasswd, "root:x:0:\n"},
		"an empty passwd":          {"", fakeImageGroup},
		"the account twice":        {fakeImagePasswd + "sandbox:x:7:7::/:/bin/sh\n", fakeImageGroup},
		"a line with a field more": {fakeImagePasswd + "x:x:5:5::/:/bin/sh:extra\n", fakeImageGroup},
		"a line with a field less": {fakeImagePasswd, fakeImageGroup + "wheel:x:10\n"},
		"a NUL in a line":          {fakeImagePasswd + "x:x:5:5:a\x00b:/:/bin/sh\n", fakeImageGroup},
		"a bare carriage return":   {fakeImagePasswd + "x:x:5:5:a\rb:/:/bin/sh\n", fakeImageGroup},
		"a passwd past the bound":  {big, fakeImageGroup},
	} {
		if p, g, err := sandboxIDFiles(tc.passwd, tc.group, runIdentity{user: "1000:1001"}); err == nil {
			t.Errorf("%s: accepted, as\n%s\n%s", name, p, g)
		}
	}
}

func TestIDFileMounts(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "sandbox-id")
	old := idFilesDir
	idFilesDir = func() (string, error) { return dir, nil }
	t.Cleanup(func() { idFilesDir = old })

	mounts, err := idFileMounts(fakeImagePasswd, fakeImageGroup, runIdentity{user: "1000:1001"})
	if err != nil {
		t.Fatalf("idFileMounts: %v", err)
	}
	if len(mounts) != 2 || mounts[0].ctr != passwdInContainer || mounts[1].ctr != groupInContainer {
		t.Fatalf("mounts = %+v, want the passwd and then the group", mounts)
	}
	for i, want := range []string{"sandbox:x:1000:1001::/home/sandbox:/bin/bash\n", "sandbox:x:1001:\n"} {
		m := mounts[i]
		if !m.ro {
			t.Errorf("%s is mounted writable", m.ctr)
		}
		got, err := os.ReadFile(m.host)
		if err != nil || !strings.Contains(string(got), want) {
			t.Errorf("%s holds %q (%v), want a line %q", m.host, got, err, want)
		}
		if runtime.GOOS != "windows" {
			if fi, err := os.Stat(m.host); err != nil || fi.Mode().Perm() != 0o444 {
				t.Errorf("%s: %v, %v; want mode 0444", m.host, fi, err)
			}
		}
	}
	if runtime.GOOS != "windows" {
		if fi, err := os.Stat(dir); err != nil || fi.Mode().Perm() != 0o700 {
			t.Errorf("the files' folder: %v, %v; want mode 0700", fi, err)
		}
	}

	// Another account gets files of its own; the same account, the same ones.
	again, err := idFileMounts(fakeImagePasswd, fakeImageGroup, runIdentity{user: "1000:1001"})
	if err != nil || again[0].host != mounts[0].host || again[1].host != mounts[1].host {
		t.Errorf("the same account was given other files: %+v, %v", again, err)
	}
	other, err := idFileMounts(fakeImagePasswd, fakeImageGroup, runIdentity{user: "1002:1003"})
	if err != nil || other[0].host == mounts[0].host || other[1].host == mounts[1].host {
		t.Errorf("another account shares a file with the first: %+v, %v", other, err)
	}

	// A file somebody changed is put back before it is mounted again.
	if err := os.Chmod(mounts[0].host, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(mounts[0].host, []byte("root:x:0:0::/:/bin/sh\nsandbox:x:0:0::/:/bin/sh\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	fixed, err := idFileMounts(fakeImagePasswd, fakeImageGroup, runIdentity{user: "1000:1001"})
	if err != nil {
		t.Fatalf("idFileMounts over a changed file: %v", err)
	}
	if got, _ := os.ReadFile(fixed[0].host); !strings.Contains(string(got), "sandbox:x:1000:1001:") || strings.Contains(string(got), "sandbox:x:0:0:") {
		t.Errorf("a changed passwd was mounted as it was found: %q", got)
	}
}

func TestWriteExactFile(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "a", "b")
	path, err := writeExactFile(dir, "f", []byte("one"), 0o444)
	if err != nil {
		t.Fatalf("writeExactFile: %v", err)
	}
	if got, _ := os.ReadFile(path); string(got) != "one" {
		t.Fatalf("the file holds %q", got)
	}
	// The same contents again: the file is used as it is.
	before, _ := os.Stat(path)
	if _, err := writeExactFile(dir, "f", []byte("one"), 0o444); err != nil {
		t.Fatalf("a second write of the same contents: %v", err)
	}
	if after, _ := os.Stat(path); !after.ModTime().Equal(before.ModTime()) {
		t.Error("a file that already held the contents was written again")
	}
	// Other contents under the same name replace it, read-only or not.
	if _, err := writeExactFile(dir, "f", []byte("two"), 0o444); err != nil {
		t.Fatalf("replacing a read-only file: %v", err)
	}
	if got, _ := os.ReadFile(path); string(got) != "two" {
		t.Fatalf("the file holds %q after it was replaced", got)
	}
	left, _ := filepath.Glob(filepath.Join(dir, "*.tmp"))
	if len(left) != 0 {
		t.Errorf("temporary files were left behind: %q", left)
	}
}
