//go:build !windows

package sandbox

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// A folder granted under a name that has a link in it is mounted at that name
// as well as at the path the links resolve to, from the same resolved source.
// macOS keeps /tmp and /var as links into /private, and every temp folder is
// under /var/folders: a folder granted as /tmp/demo was in the container only
// as /private/tmp/demo, so a command that named it as it was granted did not
// find it, and for a write no approval was offered (TEN-649). The link here is
// one the test makes, so this runs the same on Linux.
func TestSpecMountsAGrantAtTheNameItWasGivenToo(t *testing.T) {
	b := Container(ContainerOptions{})
	base, err := filepath.EvalSymlinks(t.TempDir()) // a macOS temp folder is itself behind a link
	if err != nil {
		t.Fatal(err)
	}
	real := filepath.Join(base, "real")
	for _, d := range []string{"work", "read", "write", "plain"} {
		if err := os.MkdirAll(filepath.Join(real, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	link := filepath.Join(base, "link")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	pol := Policy{
		WorkDir:    filepath.Join(link, "work"),
		ReadRoots:  []string{filepath.Join(link, "read"), filepath.Join(real, "plain")},
		WriteRoots: []string{filepath.Join(link, "write")},
	}
	spec, err := b.specFor(Command{Shell: "true"}, pol)
	if err != nil {
		t.Fatal(err)
	}
	if spec.work.host != filepath.Join(real, "work") || spec.work.ctr != filepath.Join(real, "work") || spec.work.ro {
		t.Errorf("the work mount = %+v, want the resolved folder at its own path, writable", spec.work)
	}
	list := func(ms []mount) []string {
		var out []string
		for _, m := range ms {
			rw := "rw"
			if m.ro {
				rw = "ro"
			}
			out = append(out, strings.TrimPrefix(m.host, base)+" at "+strings.TrimPrefix(m.ctr, base)+" "+rw)
		}
		slices.Sort(out)
		return out
	}
	// Each folder at its own, resolved path, as before.
	if got, want := list(spec.mounts), []string{"/real/plain at /real/plain ro", "/real/read at /real/read ro", "/real/write at /real/write rw"}; !slices.Equal(got, want) {
		t.Errorf("mounts =\n  %s\nwant\n  %s", strings.Join(got, "\n  "), strings.Join(want, "\n  "))
	}
	// And the three whose name has a link in it, at that name, with the mode
	// of the mount they repeat. The folder with no link in its name has one.
	if got, want := list(spec.aliases), []string{"/real/read at /link/read ro", "/real/work at /link/work rw", "/real/write at /link/write rw"}; !slices.Equal(got, want) {
		t.Errorf("aliases =\n  %s\nwant\n  %s", strings.Join(got, "\n  "), strings.Join(want, "\n  "))
	}
	// Every source is the resolved path: a link is never handed to the engine.
	argv, err := buildRunArgv(spec)
	if err != nil {
		t.Fatal(err)
	}
	at := 0
	for _, a := range argv {
		if strings.Contains(a, "src="+link) {
			t.Errorf("a mount's source is the link: %s", a)
		}
		if strings.Contains(a, "dst="+link+"/") {
			at++
		}
	}
	if at != 3 {
		t.Errorf("%d mounts at the granted names reach the engine, want 3:\n%s", at, strings.Join(argv, "\n"))
	}
	// A path under either name is one the container has.
	for _, p := range []string{filepath.Join(link, "read", "x"), filepath.Join(real, "read", "x"), filepath.Join(link, "work", "x")} {
		if !spec.mounted(p) {
			t.Errorf("%s is not counted as mounted", strings.TrimPrefix(p, base))
		}
	}
	if spec.mounted(filepath.Join(link, "other")) {
		t.Error("a folder that was not granted counts as mounted")
	}
}

// linkedFolders makes base/real/<each of dirs> and a link base/link to
// base/real, and returns both names. base has no link in it.
func linkedFolders(t *testing.T, dirs ...string) (real, link string) {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir()) // a macOS temp folder is itself behind a link
	if err != nil {
		t.Fatal(err)
	}
	real, link = filepath.Join(base, "real"), filepath.Join(base, "link")
	for _, d := range dirs {
		if err := os.MkdirAll(filepath.Join(real, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	return real, link
}

// The name a folder was granted under gives way wherever it could change
// what the container has of its own. A Mac's /etc is a link, and a folder
// granted as /etc was laid over the container's /etc: the engine could not
// put the hostname there and no run started (found in review, on a real
// engine). The folder is then reached at its resolved path, as before.
func TestSpecDoesNotMountAnAliasOverTheContainersOwn(t *testing.T) {
	for _, c := range []struct {
		at   string
		want bool
	}{
		// The two the backend mounts a filesystem of its own at, and above them.
		{"/tmp", false}, {sandboxHome, false}, {"/home", false}, {"/", false},
		// The image's software and configuration: at, above or inside.
		{"/etc", false}, {"/etc/ssl", false}, {"/etc/passwd", false}, {"/usr", false}, {"/usr/local/share/x", false},
		{"/opt/tools", false}, {"/bin", false}, {"/lib64", false}, {"/root", false}, {"/run/x", false},
		// The kernel's.
		{"/proc", false}, {"/proc/1", false}, {"/sys/fs", false}, {"/dev/shm", false},
		// The image's other folders: not replaced, and a grant may sit inside.
		{"/var", false}, {"/mnt", false}, {"/srv", false}, {"/media", false},
		{"/tmp/demo", true}, {"/var/folders/ab/T/x", true}, {"/var/log", true}, {"/home/someone/project", true},
		{"/home/sandbox/x", true}, {"/mnt/disk", true},
		// Names an image has nothing at.
		{"/Users/someone/project", true}, {"/data", true}, {"/etcetera", true}, {"/variable/x", true}, {"/tmpfiles", true},
	} {
		a, ok := containerAlias(c.at, mount{host: "/somewhere/real"})
		if !ok || a.ctr != c.at {
			t.Fatalf("containerAlias(%s) = %+v, %v", c.at, a, ok)
		}
		if got := aliasAllowed(a); got != c.want {
			t.Errorf("a second name at %s: allowed %v, want %v", c.at, got, c.want)
		}
	}
	if a, ok := containerAlias("/tmp/demo", mount{host: "/private/tmp/demo"}); !ok || !aliasAllowed(a) || a.ctr != "/tmp/demo" || a.host != "/private/tmp/demo" {
		t.Errorf("the alias of /tmp/demo = %+v, %v", a, ok)
	}
	if _, ok := containerAlias("/plain/folder", mount{host: "/plain/folder"}); ok {
		t.Error("a folder with no link in its name got an alias")
	}
}

// specFor asks that rule for every second name: one it refuses is left out,
// and the folder keeps its own place.
func TestSpecLeavesOutASecondNameTheRuleRefuses(t *testing.T) {
	real, link := linkedFolders(t, "work", "read", "kept")
	aliasNotOver = append(aliasNotOver, filepath.Join(link, "read"))
	t.Cleanup(func() { aliasNotOver = aliasNotOver[:len(aliasNotOver)-1] })
	spec, err := Container(ContainerOptions{}).specFor(Command{Shell: "true"}, Policy{
		WorkDir:   filepath.Join(real, "work"),
		ReadRoots: []string{filepath.Join(link, "read"), filepath.Join(link, "kept")},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(spec.aliases) != 1 || spec.aliases[0].ctr != filepath.Join(link, "kept") {
		t.Errorf("aliases = %+v, want the one the rule allows", spec.aliases)
	}
	if len(spec.mounts) != 2 {
		t.Errorf("mounts = %+v, want both folders at their own place", spec.mounts)
	}
}

// One folder granted under more than one name is one mount and one second
// name, with the widest access it was granted under any of them: the engine
// refuses two mounts at one place, and a folder that is writable is not
// read-only by its other name.
func TestSpecGivesAFolderGrantedTwiceOneSecondNameAndItsWidestMode(t *testing.T) {
	real, link := linkedFolders(t, "work", "x", "y")
	spec, err := Container(ContainerOptions{}).specFor(Command{Shell: "true"}, Policy{
		WorkDir: filepath.Join(real, "work"),
		// x: writable by its own name, read-only by the linked one.
		// y: both ways by the linked name.
		WriteRoots: []string{filepath.Join(real, "x"), filepath.Join(link, "y")},
		ReadRoots:  []string{filepath.Join(link, "x"), filepath.Join(link, "y")},
	})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, a := range spec.aliases {
		got = append(got, strings.TrimPrefix(a.ctr, link)+" "+boolWord(a.ro, "ro", "rw")+" from "+strings.TrimPrefix(a.host, real))
	}
	slices.Sort(got)
	if want := []string{"/x rw from /x", "/y rw from /y"}; !slices.Equal(got, want) {
		t.Errorf("aliases = %q, want %q", got, want)
	}
	if len(spec.mounts) != 2 {
		t.Errorf("mounts = %+v, want one for each folder", spec.mounts)
	}
	if _, err := buildRunArgv(spec); err != nil {
		t.Errorf("the run's arguments: %v", err)
	}
}

// A second name is part of the run an approval is given for: the same folder
// asked for by its linked name is another run than by its own.
func TestGrantedRunHashCountsTheSecondName(t *testing.T) {
	b, _ := fakeDocker(t)
	real, link := linkedFolders(t, "x")
	hash := func(dir string) string {
		t.Helper()
		refused := Result{ExitCode: 1, Violations: []Violation{{Kind: "filesystem", Detail: "read-only", Path: dir}}}
		h, err := b.GrantedRunHash(context.Background(), Command{Shell: "touch x"}, Policy{Network: NetNone, Enforce: true}, refused)
		if err != nil || h == "" {
			t.Fatalf("GrantedRunHash: %q, %v", h, err)
		}
		return h
	}
	own, linked := hash(filepath.Join(real, "x")), hash(filepath.Join(link, "x"))
	if own == linked {
		t.Error("a folder asked for by a name with a link in it has the digest of the same folder by its own name: the second mount is not in what was approved")
	}
	if again := hash(filepath.Join(link, "x")); again != linked {
		t.Error("the same run by the linked name hashed differently twice")
	}
}
