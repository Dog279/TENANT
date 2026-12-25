package osys

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func testRoots(t *testing.T) (Roots, string, string) {
	t.Helper()
	base := t.TempDir()
	allowed := filepath.Join(base, "tenant")
	denied := filepath.Join(base, "windows")
	for _, d := range []string{allowed, denied} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return Roots{Deny: []string{denied}, Write: []string{allowed}}, allowed, denied
}

func TestRoots_DenyBlocksReadAndWrite(t *testing.T) {
	r, _, denied := testRoots(t)
	target := filepath.Join(denied, "secret.txt")

	for _, write := range []bool{false, true} {
		err := r.Check(target, write)
		if err == nil {
			t.Fatalf("write=%v: denied root must be refused", write)
		}
		if !strings.Contains(err.Error(), "protected directory") {
			t.Errorf("write=%v: unhelpful error: %v", write, err)
		}
		if !strings.Contains(err.Error(), "not approvable") {
			t.Errorf("write=%v: refusal should state it is not approvable: %v", write, err)
		}
	}
}

func TestRoots_WriteConfinedButReadsBroad(t *testing.T) {
	r, allowed, _ := testRoots(t)
	outside := filepath.Join(t.TempDir(), "elsewhere.txt")

	if err := r.Check(filepath.Join(allowed, "notes.md"), true); err != nil {
		t.Errorf("write inside an allowed root must pass: %v", err)
	}
	if err := r.Check(outside, true); err == nil {
		t.Error("write outside the write roots must be refused")
	} else if !strings.Contains(err.Error(), "outside the writable roots") {
		t.Errorf("unhelpful error: %v", err)
	}
	if err := r.Check(outside, false); err != nil {
		t.Errorf("read outside the write roots should still be allowed: %v", err)
	}
}

func TestRoots_RefusesDotDotEscape(t *testing.T) {
	r, allowed, denied := testRoots(t)
	escape := filepath.Join(allowed, "..", filepath.Base(denied), "pwned.txt")

	if err := r.Check(escape, true); err == nil {
		t.Fatalf("%q climbs into the denied root and must be refused", escape)
	}
}

func TestRoots_ChecksNonexistentPathsViaParent(t *testing.T) {
	r, allowed, denied := testRoots(t)

	if err := r.Check(filepath.Join(allowed, "sub", "deep", "new.txt"), true); err != nil {
		t.Errorf("a new file under an allowed root must be permitted: %v", err)
	}
	if err := r.Check(filepath.Join(denied, "sub", "new.txt"), true); err == nil {
		t.Error("a new file under a denied root must be refused")
	}
}

func TestRoots_RefusesSymlinkEscape(t *testing.T) {
	r, allowed, denied := testRoots(t)
	link := filepath.Join(allowed, "backdoor")
	if err := os.Symlink(denied, link); err != nil {
		t.Skipf("symlinks unavailable on this host/user: %v", err)
	}
	if err := r.Check(filepath.Join(link, "pwned.txt"), true); err == nil {
		t.Fatal("a symlink into a denied root must be refused")
	}
}

func TestRoots_CaseInsensitiveOnWindows(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("windows-only semantics")
	}
	r, _, denied := testRoots(t)
	if err := r.Check(strings.ToUpper(filepath.Join(denied, "x.txt")), false); err == nil {
		t.Error("case variation must not bypass a denied root")
	}
}

func TestRoots_EmptyIsUnrestricted(t *testing.T) {
	var r Roots
	if err := r.Check(filepath.Join(t.TempDir(), "anything.txt"), true); err != nil {
		t.Errorf("unconfigured roots must not restrict: %v", err)
	}
}

func TestRoots_RefusesDanglingSymlinkEscape(t *testing.T) {
	r, allowed, denied := testRoots(t)
	link := filepath.Join(allowed, "innocent.txt")
	if err := os.Symlink(filepath.Join(denied, "created-through-link.txt"), link); err != nil {
		t.Skipf("symlinks unavailable on this host/user: %v", err)
	}
	if err := r.Check(link, true); err == nil || !strings.Contains(err.Error(), "protected directory") {
		t.Fatalf("a dangling symlink into a denied root must be refused, got %v", err)
	}
}

func TestRoots_RefusesSymlinkLoop(t *testing.T) {
	r, allowed, _ := testRoots(t)
	a, b := filepath.Join(allowed, "a"), filepath.Join(allowed, "b")
	if err := os.Symlink(b, a); err != nil {
		t.Skipf("symlinks unavailable on this host/user: %v", err)
	}
	if err := os.Symlink(a, b); err != nil {
		t.Fatal(err)
	}
	if err := r.Check(filepath.Join(a, "x.txt"), true); err == nil {
		t.Fatal("a path through a symlink loop must be refused")
	}
}

func protectRoots(t *testing.T) (r Roots, base, cfg, settings string) {
	t.Helper()
	base = t.TempDir()
	cfg = filepath.Join(base, "cfg")
	if err := os.MkdirAll(cfg, 0o755); err != nil {
		t.Fatal(err)
	}
	settings = filepath.Join(cfg, "settings.main.json")
	for _, f := range []string{settings, filepath.Join(cfg, "config.json")} {
		if err := os.WriteFile(f, []byte(`{"permissions":{"write":"ask"}}`), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	r = Roots{
		Write:   []string{base},
		Protect: []string{filepath.Join(cfg, "settings.*.json"), filepath.Join(cfg, "config.json")},
	}
	return r, base, cfg, settings
}

func wantHardRefusal(t *testing.T, what string, err error) {
	t.Helper()
	if err == nil {
		t.Errorf("%s: a write to a protected file must be refused", what)
		return
	}
	for _, want := range []string{"protected file", "hard boundary", "not approvable"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("%s: refusal should say %q: %v", what, want, err)
		}
	}
}

func TestRoots_ProtectRefusesEveryPathToTheFile(t *testing.T) {
	r, base, cfg, settings := protectRoots(t)
	if err := os.MkdirAll(filepath.Join(base, "other"), 0o755); err != nil {
		t.Fatal(err)
	}

	paths := map[string]string{
		"absolute":            settings,
		"dot-dot":             filepath.Join(base, "other", "..", "cfg", "settings.main.json"),
		"case variant":        filepath.Join(cfg, "SETTINGS.Main.JSON"),
		"case variant, new":   filepath.Join(cfg, "SETTINGS.Other.JSON"),
		"long-s spelling":     filepath.Join(cfg, "ſettings.main.json"),
		"another agent":       filepath.Join(cfg, "settings.new-agent.json"),
		"beneath (as a dir)":  filepath.Join(cfg, "settings.main.json", "x"),
		"exact-name entry":    filepath.Join(cfg, "config.json"),
		"dot-dot, exact name": filepath.Join(cfg, "..", "cfg", "config.json"),
	}
	if err := os.Symlink(cfg, filepath.Join(base, "cfglink")); err == nil {
		paths["symlinked dir"] = filepath.Join(base, "cfglink", "settings.main.json")
		dangling := filepath.Join(base, "innocent.json")
		if err := os.Symlink(filepath.Join(cfg, "settings.later.json"), dangling); err != nil {
			t.Fatal(err)
		}
		paths["dangling symlink"] = dangling
	} else {
		t.Logf("symlinks unavailable on this host/user, skipping those cases: %v", err)
	}
	for what, p := range paths {
		wantHardRefusal(t, what, r.Check(p, true))
	}

	t.Chdir(cfg)
	wantHardRefusal(t, "relative to the working directory", r.Check("settings.main.json", true))
	t.Chdir(base)
	wantHardRefusal(t, "relative with a dir", r.Check(filepath.Join("cfg", "settings.main.json"), true))
}

func TestRoots_ProtectRefusesHardLink(t *testing.T) {
	r, base, _, settings := protectRoots(t)
	alias := filepath.Join(base, "alias.json")
	if err := os.Link(settings, alias); err != nil {
		t.Skipf("hard links unavailable here: %v", err)
	}
	wantHardRefusal(t, "hard link", r.Check(alias, true))
}

func TestRoots_ProtectLeavesReadsAndNeighbours(t *testing.T) {
	r, base, cfg, settings := protectRoots(t)
	if err := r.Check(settings, false); err != nil {
		t.Errorf("reading a protected file must stay allowed: %v", err)
	}
	for _, p := range []string{
		filepath.Join(cfg, "soul.main.toml"),
		filepath.Join(cfg, "notes", "settings.main.json"),
		filepath.Join(cfg, "settings.main.json.bak"),
		filepath.Join(base, "settings.main.json"),
	} {
		if err := r.Check(p, true); err != nil {
			t.Errorf("%s is not protected and must stay writable: %v", p, err)
		}
	}
}

func TestRoots_ProtectAppliesWithoutWriteRoots(t *testing.T) {
	r, _, _, settings := protectRoots(t)
	r.Write = nil
	wantHardRefusal(t, "no write roots", r.Check(settings, true))
}

func TestRoots_ProtectSeesThroughFirmlinks(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("macOS firmlinks")
	}
	r, _, cfg, _ := protectRoots(t)
	r.Write = nil
	real, err := filepath.EvalSymlinks(cfg)
	if err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join("/System/Volumes/Data", real)
	a, aerr := os.Stat(alias)
	b, berr := os.Stat(real)
	if aerr != nil || berr != nil || !os.SameFile(a, b) {
		t.Skipf("no firmlinked data volume here (%v, %v)", aerr, berr)
	}
	wantHardRefusal(t, "firmlinked dir, new file", r.Check(filepath.Join(alias, "settings.other.json"), true))
}

func secretRoots(t *testing.T) (r Roots, base, creds, key string) {
	t.Helper()
	base = t.TempDir()
	cfg, ssh := filepath.Join(base, "cfg"), filepath.Join(base, "home", ".ssh")
	for _, d := range []string{cfg, ssh} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	creds, key = filepath.Join(cfg, "credentials.json"), filepath.Join(ssh, "id_ed25519")
	for _, f := range []string{creds, key} {
		if err := os.WriteFile(f, []byte("s3cret"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return Roots{Write: []string{base}, Secret: []string{creds, ssh}}, base, creds, key
}

func wantSecretRefusal(t *testing.T, what string, err error) {
	t.Helper()
	if err == nil {
		t.Errorf("%s: a secret must be refused", what)
		return
	}
	for _, want := range []string{"holds secrets", "hard boundary", "not approvable"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("%s: refusal should say %q: %v", what, want, err)
		}
	}
}

func TestRoots_SecretRefusesReadsAndWrites(t *testing.T) {
	r, base, creds, key := secretRoots(t)
	cfg, ssh := filepath.Dir(creds), filepath.Dir(key)
	paths := map[string]string{
		"secret file":             creds,
		"file in a secret dir":    key,
		"the secret dir":          ssh,
		"new file in secret dir":  filepath.Join(ssh, "authorized_keys"),
		"case variant":            filepath.Join(cfg, "Credentials.JSON"),
		"dot-dot":                 filepath.Join(base, "home", "..", "cfg", "credentials.json"),
		"dot-dot into secret dir": filepath.Join(ssh, "..", ".ssh", "config"),
	}
	if err := os.Link(creds, filepath.Join(base, "creds-alias")); err == nil {
		paths["hard link to a secret file"] = filepath.Join(base, "creds-alias")
	}
	if err := os.Link(key, filepath.Join(base, "key-alias")); err == nil {
		paths["hard link into a secret dir"] = filepath.Join(base, "key-alias")
	}
	if err := os.Symlink(cfg, filepath.Join(base, "cfglink")); err == nil {
		paths["symlinked dir"] = filepath.Join(base, "cfglink", "credentials.json")
		if err := os.Symlink(filepath.Join(ssh, "new_key"), filepath.Join(base, "innocent")); err != nil {
			t.Fatal(err)
		}
		paths["dangling symlink into a secret dir"] = filepath.Join(base, "innocent")
	} else {
		t.Logf("symlinks unavailable on this host/user, skipping those cases: %v", err)
	}
	for what, p := range paths {
		for _, write := range []bool{false, true} {
			wantSecretRefusal(t, fmt.Sprintf("%s (write=%v)", what, write), r.Check(p, write))
		}
	}
	t.Chdir(cfg)
	wantSecretRefusal(t, "relative to the working directory", r.Check("credentials.json", false))

	for _, p := range []string{filepath.Join(cfg, "config.toml"), filepath.Join(base, "home", ".sshrc"), filepath.Join(base, "home", "notes.md")} {
		for _, write := range []bool{false, true} {
			if err := r.Check(p, write); err != nil {
				t.Errorf("%s (write=%v) is not a secret: %v", p, write, err)
			}
		}
	}
}

func TestRoots_CheckOpenedRecognisesByIdentity(t *testing.T) {
	pr, _, _, settings := protectRoots(t)
	sr, base, creds, key := secretRoots(t)
	r := Roots{Protect: pr.Protect, Secret: sr.Secret}
	stat := func(p string) fs.FileInfo {
		t.Helper()
		fi, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		return fi
	}
	if err := r.CheckOpenedWrite(stat(settings)); err == nil || !strings.Contains(err.Error(), "protected file") {
		t.Errorf("an open Protect file must be refused to writes: %v", err)
	}
	if err := r.CheckOpenedRead(stat(settings)); err != nil {
		t.Errorf("an open Protect file may be read: %v", err)
	}
	for _, p := range []string{creds, key} {
		for name, check := range map[string]func(fs.FileInfo) error{"write": r.CheckOpenedWrite, "read": r.CheckOpenedRead} {
			if err := check(stat(p)); err == nil || !strings.Contains(err.Error(), "holds secrets") {
				t.Errorf("an open secret (%s) must be refused to a %s: %v", filepath.Base(p), name, err)
			}
		}
	}
	ordinary := filepath.Join(base, "notes.md")
	if err := os.WriteFile(ordinary, []byte("s3cret"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := r.CheckOpenedWrite(stat(ordinary)); err != nil {
		t.Errorf("an ordinary file is not guarded: %v", err)
	}
}

func TestRoots_EntriesAreLiteralApartFromStar(t *testing.T) {
	base := t.TempDir()
	key := filepath.Join(base, "sa[prod].json")
	r := Roots{Secret: []string{key}}
	wantSecretRefusal(t, "the literal name", r.Check(key, false))
	for _, p := range []string{filepath.Join(base, "sap.json"), filepath.Join(base, "sa?prod?.json")} {
		if err := r.Check(p, false); err != nil {
			t.Errorf("%s is a different file and must stay readable: %v", p, err)
		}
	}
}

func TestWildcardMatch(t *testing.T) {
	for _, c := range []struct {
		pattern, name string
		want          bool
	}{
		{"settings.*.json", "settings.main.json", true},
		{"settings.*.json", "settings..json", true},
		{"settings.*.json", "settings.json", false},
		{"settings.*.json", "settings.main.json.tmp", false},
		{"settings.*.json.tmp", "settings.main.json.tmp", true},
		{"a*b*c", "a-x-b-y-c", true},
		{"a*b*c", "a-c-b", false},
		{"sa[prod].json", "sa[prod].json", true},
		{"sa[prod].json", "sap.json", false},
		{"*", "", true},
	} {
		if got := wildcardMatch(c.pattern, c.name); got != c.want {
			t.Errorf("wildcardMatch(%q, %q) = %v, want %v", c.pattern, c.name, got, c.want)
		}
	}
}

func TestRoots_ProtectWindowsNameForms(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("windows-only semantics")
	}
	r, _, _, settings := protectRoots(t)
	for _, p := range []string{settings + ".", settings + " ", settings + "::$DATA"} {
		wantHardRefusal(t, p, r.Check(p, true))
	}
}

func TestDefaultDeny_CoversTheDangerousPlaces(t *testing.T) {
	d := DefaultDeny()
	if len(d) == 0 {
		t.Fatal("default deny list is empty")
	}
	joined := strings.ToLower(strings.Join(d, "|"))
	want := "windows"
	if runtime.GOOS != "windows" {
		want = "/etc"
	}
	if !strings.Contains(joined, want) {
		t.Errorf("default deny should cover %q, got %v", want, d)
	}
}

func TestDefaultDenyRefusesDevAndProc(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no /dev on Windows")
	}
	r := Roots{Deny: DefaultDeny()}
	for _, p := range []string{"/dev/fd/3", "/dev/null", "/dev/stdin", "/proc/self/fd/3"} {
		if err := r.Check(p, false); err == nil || !strings.Contains(err.Error(), "hard boundary") {
			t.Errorf("%s must be refused, got %v", p, err)
		}
	}
}

func TestAHardLinkToASecretIsRefusedByPath(t *testing.T) {
	data, other := t.TempDir(), t.TempDir()
	db := filepath.Join(data, "episodes.db")
	if err := os.WriteFile(db, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(other, "notes.md")
	if err := os.Link(db, link); err != nil {
		t.Skipf("hard links unavailable here: %v", err)
	}
	r := Roots{Secret: []string{filepath.Join(data, "*.db")}}
	if _, err := r.Resolve(link, false); err == nil || !strings.Contains(err.Error(), "holds secrets") {
		t.Errorf("a hard link to a database must be refused before os_read opens it, got %v", err)
	}
}

func otherSpelling(t *testing.T, dir, name, spelled string) {
	t.Helper()
	made := filepath.Join(dir, name)
	if err := os.MkdirAll(made, 0o700); err != nil {
		t.Fatal(err)
	}
	a, err := os.Stat(made)
	if err != nil {
		t.Fatal(err)
	}
	if b, err := os.Stat(filepath.Join(dir, spelled)); err != nil || !os.SameFile(a, b) {
		t.Skipf("this file system keeps %q and %q apart", name, spelled)
	}
}

func TestRoots_AnotherSpellingOfAListedFolderIsRefused(t *testing.T) {
	for _, tc := range []struct{ name, listed, spelled, below string }{
		{"ligature, deep", "Firefox", "\ufb01refox", "Profiles/x/logins.json"},
		{"ligature, new file in a new folder", "profiles", "pro\ufb01les", "deep/a.md"},
		{"ligature, new file", "profiles", "pro\ufb01les", "b.md"},
		{"ligature, the folder itself", "profiles", "pro\ufb01les", ""},
		{"sharp s", ".ssh", ".\u00dfh", "authorized_keys"},
		{"letter case", "Private", "private", "a.md"},
		{"accent as its own character", "caf\u00e9", "cafe\u0301", "deep/a.md"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			base := t.TempDir()
			otherSpelling(t, base, tc.listed, tc.spelled)
			listed := filepath.Join(base, tc.listed)
			if tc.name == "ligature, deep" {
				if err := os.MkdirAll(filepath.Join(listed, "Profiles", "x"), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(listed, "Profiles", "x", "logins.json"), []byte("s3cret"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			target := filepath.Join(base, tc.spelled, filepath.FromSlash(tc.below))
			for list, r := range map[string]Roots{
				"secret":          {Secret: []string{listed}},
				"secret wildcard": {Secret: []string{filepath.Join(base, tc.listed[:2]+"*")}},
				"protected":       {Protect: []string{listed}},
				"denied":          {Deny: []string{listed}},
			} {
				if err := r.Check(target, true); err == nil || !strings.Contains(err.Error(), "hard boundary") {
					t.Errorf("%s: a write to %s must be refused, got %v", list, target, err)
				}
				err := r.Check(target, false)
				if refused := err != nil; refused != (list != "protected") {
					t.Errorf("%s: a read of %s: %v", list, target, err)
				}
				if err := r.Check(filepath.Join(base, "other", "a.md"), true); err != nil {
					t.Errorf("%s: a neighbour must stay writable: %v", list, err)
				}
			}
		})
	}
}

func TestADeniedFolderNotMadeYetIsRefusedInAnyLetterCase(t *testing.T) {
	base := t.TempDir()
	r := Roots{Deny: []string{filepath.Join(base, "Private")}}
	if err := r.Check(filepath.Join(base, "private", "a.md"), true); err == nil {
		t.Error("a write that would make the denied folder must be refused")
	}
}

func TestFileToolsRefuseAnotherSpellingAndLeaveNothing(t *testing.T) {
	base := t.TempDir()
	otherSpelling(t, base, ".ssh", ".\u00dfh")
	otherSpelling(t, base, "Firefox", "\ufb01refox")
	login := filepath.Join(base, "Firefox", "x", "logins.json")
	if err := os.MkdirAll(filepath.Dir(login), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(login, []byte("s3cret"), 0o600); err != nil {
		t.Fatal(err)
	}
	asked := 0
	d := NewDispatcher(&Service{}, Policy{
		Confirm: func(context.Context, string, string) bool { asked++; return true },
		Roots:   Roots{Secret: []string{filepath.Join(base, ".ssh"), filepath.Join(base, "Firefox")}},
	})
	for tool, args := range map[string]map[string]any{
		"os_read_file":   {"path": filepath.Join(base, "\ufb01refox", "x", "logins.json")},
		"os_list_dir":    {"path": filepath.Join(base, "\ufb01refox", "x")},
		"os_write_file":  {"path": filepath.Join(base, ".\u00dfh", "authorized_keys"), "content": "x"},
		"os_append_file": {"path": filepath.Join(base, ".\u00dfh", "config"), "content": "x"},
		"os_make_dir":    {"path": filepath.Join(base, ".\u00dfh", "new")},
	} {
		out, isErr, err := d.Dispatch(context.Background(), call(tool, args))
		if err != nil || !isErr || !strings.Contains(out, "holds secrets") {
			t.Errorf("%s: %q, %v, %v; want a refusal", tool, out, isErr, err)
		}
	}
	if asked != 0 {
		t.Errorf("a refused call asked for approval %d time(s)", asked)
	}
	if left, err := os.ReadDir(filepath.Join(base, ".ssh")); err != nil || len(left) != 0 {
		t.Errorf("a refusal left %v in the secret folder (%v)", left, err)
	}
}

func TestRefusalsPromiseOnlyWhatIsEnforced(t *testing.T) {
	r, base, creds, _ := secretRoots(t)
	_, err := r.Resolve(creds, false)
	var s *SecretError
	if !errors.As(err, &s) || s.Entry != creds || s.By != "" {
		t.Fatalf("Resolve of a secret: %v", err)
	}
	if want := "refused: " + s.Target + " holds secrets or is a database Tenant keeps open (" + creds + "), and the file tools may never read or write it. This is a hard boundary — it is not approvable. Do not try to reach it another way, a shell command or code included. If you need something from it, ask the operator"; err.Error() != want {
		t.Errorf("the file tools' refusal:\n%s\nwant\n%s", err, want)
	}
	named := (&SecretError{Target: "/x/key", Entry: "/x", By: "this command names it"}).Error()
	if want := "refused: /x/key holds secrets or is a database Tenant keeps open (/x), and this command names it. No command or code may read or write it, whatever the exec permission is. This is a hard boundary — it is not approvable. Do not try to reach it another way. If you need something from it, ask the operator"; named != want {
		t.Errorf("a command's refusal:\n%s\nwant\n%s", named, want)
	}
	guarded := filepath.Join(base, "settings.main.json")
	_, perr := Roots{Protect: []string{guarded}}.Resolve(guarded, true)
	if perr == nil {
		t.Fatal("a protected file was not refused")
	}
	target, _ := resolve(guarded)
	if want := "refused: " + target + " is a protected file (" + guarded + ") that the file tools may never write. This is a hard boundary — it is not approvable. Do not try to change it another way, a shell command or code included: if it needs changing, ask the operator to do it"; perr.Error() != want {
		t.Errorf("a protected file's refusal:\n%s\nwant\n%s", perr, want)
	}
	for _, text := range []string{err.Error(), named, perr.Error()} {
		if strings.Contains(text, "any other path") || strings.Contains(text, "refused too") {
			t.Errorf("the refusal still promises what is not enforced: %s", text)
		}
	}
	fi, serr := os.Stat(creds)
	if serr != nil {
		t.Fatal(serr)
	}
	if oerr := r.CheckOpenedRead(fi); !errors.As(oerr, &s) || s.Entry != creds {
		t.Errorf("CheckOpenedRead of a secret: %v", oerr)
	}
}

func TestNamedPaths(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "data [prod]")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"facts.db", "OLD.DB", "notes.md"} {
		if err := os.WriteFile(filepath.Join(dir, name), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	real, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	got := NamedPaths([]string{filepath.Join(dir, "*.db"), filepath.Join(dir, "*.key"), filepath.Join(dir, "gone", "*.db")})
	slices.Sort(got)
	if want := []string{filepath.Join(real, "OLD.DB"), filepath.Join(real, "facts.db")}; !slices.Equal(got, want) {
		t.Errorf("NamedPaths = %q, want %q", got, want)
	}
}
