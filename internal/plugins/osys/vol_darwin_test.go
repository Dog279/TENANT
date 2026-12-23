package osys

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func TestFileToolsRefuseAPathByInodeNumber(t *testing.T) {
	base := t.TempDir()
	secret := filepath.Join(base, "Firefox")
	deep := filepath.Join(secret, "Profiles", "x")
	if err := os.MkdirAll(deep, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(deep, "logins.json"), []byte("s3cret"), 0o600); err != nil {
		t.Fatal(err)
	}
	numbered := func(p string) string {
		var st syscall.Stat_t
		if err := syscall.Stat(p, &st); err != nil {
			t.Fatal(err)
		}
		return fmt.Sprintf(".vol/%d/%d", st.Dev, st.Ino)
	}
	folder, file := numbered(deep), numbered(filepath.Join(deep, "logins.json"))
	if b, err := os.ReadFile("/" + folder + "/logins.json"); err != nil || string(b) != "s3cret" {
		t.Skipf("no /.vol here: %v", err)
	}
	link := filepath.Join(base, "notes.txt")
	if err := os.Symlink("/"+folder+"/logins.json", link); err != nil {
		t.Fatal(err)
	}
	for _, deny := range [][]string{nil, DefaultDeny()} {
		asked := 0
		d := NewDispatcher(&Service{}, Policy{
			AllowWrite: true,
			Confirm:    func(context.Context, string, string) bool { asked++; return true },
			Roots:      Roots{Deny: deny, Secret: []string{secret}},
		})
		for _, tc := range []struct{ tool, path string }{
			{"os_read_file", "/" + folder + "/logins.json"},
			{"os_read_file", "/" + file},
			{"os_read_file", "//" + folder + "/logins.json"},
			{"os_read_file", "/private/../" + folder + "/logins.json"},
			{"os_read_file", "/" + strings.Replace(folder, ".vol", ".VOL", 1) + "/logins.json"},
			{"os_read_file", link},
			{"os_list_dir", "/" + folder},
			{"os_list_dir", "/" + numbered("/etc/ssh")},
			{"os_write_file", "/" + folder + "/new.txt"},
			{"os_append_file", "/" + folder + "/new.txt"},
		} {
			out, isErr, err := d.Dispatch(context.Background(), call(tc.tool, map[string]any{"path": tc.path, "content": "x"}))
			if err != nil || !isErr || !strings.Contains(out, "hard boundary") && !strings.Contains(out, "holds secrets") {
				t.Errorf("deny list %q, %s %s: %q, %v, %v; want a refusal", deny, tc.tool, tc.path, out, isErr, err)
			}
		}
		if asked != 0 {
			t.Errorf("a refused call asked for approval %d time(s)", asked)
		}
	}
	if left, err := os.ReadDir(deep); err != nil || len(left) != 1 {
		t.Errorf("a refusal left %v in the secret folder (%v)", left, err)
	}
}
