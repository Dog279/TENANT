package sandbox

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestFolderOwnerLets(t *testing.T) {
	for name, tc := range map[string]struct {
		o        folderOwner
		uid, gid uint64
		want     bool
	}{
		"the owner of a 0755 folder":            {folderOwner{uid: 1000, gid: 1000, mode: 0o755}, 1000, 1000, true},
		"a stranger to a 0755 folder":           {folderOwner{uid: 1000, gid: 1000, mode: 0o755}, 65532, 65532, false},
		"a stranger to a 0700 folder":           {folderOwner{uid: 0, gid: 0, mode: 0o700}, 65532, 65532, false},
		"a stranger to a 0777 folder":           {folderOwner{uid: 0, gid: 0, mode: 0o777}, 65532, 65532, true},
		"the group of a 0775 folder":            {folderOwner{uid: 0, gid: 50, mode: 0o775}, 1000, 50, true},
		"the group of a 0755 folder":            {folderOwner{uid: 0, gid: 50, mode: 0o755}, 1000, 50, false},
		"write without search is not enough":    {folderOwner{uid: 0, gid: 0, mode: 0o752}, 65532, 65532, false},
		"the owner of a folder closed to them":  {folderOwner{uid: 1000, gid: 1000, mode: 0o577}, 1000, 1000, false},
		"the sticky bit changes nothing here":   {folderOwner{uid: 0, gid: 0, mode: 0o777 | os.ModeSticky}, 65532, 65532, true},
		"the mapped uid 0 of a rootless engine": {folderOwner{uid: 1001, gid: 1002, mode: 0o700}, 1001, 1002, true},
	} {
		if got := tc.o.lets(tc.uid, tc.gid); got != tc.want {
			t.Errorf("%s: lets = %v, want %v", name, got, tc.want)
		}
	}
}

func TestOwnerNoteFor(t *testing.T) {
	// Tenant as root, the image's user, a folder root made.
	n := ownerNoteFor("/srv/data", folderOwner{uid: 0, gid: 0, mode: 0o755}, "65532:65532", 65532, 65532)
	for _, want := range []string{
		"ran as uid:gid 65532:65532, and /srv/data belongs to uid:gid 0:0 with mode 0755",
		"not the sandbox",
		"`setfacl -R -m u:65532:rwX /srv/data`",
		"`setfacl -R -d -m u:65532:rwX /srv/data`",
	} {
		if !strings.Contains(n, want) {
			t.Errorf("the note lacks %q:\n%s", want, n)
		}
	}
	if strings.Contains(n, "inside the container") {
		t.Errorf("the note speaks of a mapping where the ids are the same:\n%s", n)
	}
	// An engine that maps ids: the line to paste names the id on this machine.
	n = ownerNoteFor("/home/pat/my project", folderOwner{uid: 1001, gid: 1002, mode: 0o700}, "65532:65532", 231067, 231067)
	for _, want := range []string{
		"uid:gid 65532:65532 inside the container, which is uid 231067 on this machine",
		"`setfacl -R -m u:231067:rwX '/home/pat/my project'`",
	} {
		if !strings.Contains(n, want) {
			t.Errorf("the note lacks %q:\n%s", want, n)
		}
	}
	// Nothing to say where the mode lets the user in, or a list might.
	if n := ownerNoteFor("/w", folderOwner{uid: 1000, gid: 1000, mode: 0o755}, "1000:1000", 1000, 1000); n != "" {
		t.Errorf("a note for a folder its user can write: %s", n)
	}
	if n := ownerNoteFor("/w", folderOwner{uid: 0, gid: 0, mode: 0o755, acl: true}, "65532:65532", 65532, 65532); n != "" {
		t.Errorf("a note for a folder with an access control list: %s", n)
	}
}

func TestShellQuote(t *testing.T) {
	for in, want := range map[string]string{
		"/srv/data":         "/srv/data",
		"/home/pat/a b":     "'/home/pat/a b'",
		"/tmp/it's":         `'/tmp/it'\''s'`,
		"/tmp/$(id)":        "'/tmp/$(id)'",
		"/tmp/a;b":          "'/tmp/a;b'",
		"":                  "''",
		"/opt/app_1.2-x+y@": "/opt/app_1.2-x+y@",
	} {
		if got := shellQuote(in); got != want {
			t.Errorf("shellQuote(%q) = %s, want %s", in, got, want)
		}
	}
}

// GiveScratch changes nothing for a backend whose commands are Tenant's own
// user, and nothing as anyone but root: who owns a folder is then already
// right, or not Tenant's to change.
func TestGiveScratchLeavesAFolderAloneUnlessTenantIsRoot(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("this test is for an account that cannot give a folder away")
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "f"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	before, _ := os.Stat(dir)
	for _, b := range []Backend{Host(), Container(ContainerOptions{Endpoint: "npipe:////./pipe/" + t.Name()})} {
		if err := GiveScratch(b, dir); err != nil {
			t.Errorf("GiveScratch on %s: %v", b.Name(), err)
		}
	}
	if after, _ := os.Stat(dir); after.Mode() != before.Mode() {
		t.Errorf("the folder's mode changed: %v, was %v", after.Mode(), before.Mode())
	}
	if got, err := os.ReadFile(filepath.Join(dir, "f")); err != nil || string(got) != "x" {
		t.Errorf("the file in it: %q, %v", got, err)
	}
}
