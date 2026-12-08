package sandbox

// container_idfiles.go: a name for the run user. On an engine where a command
// runs as Tenant's own user (container_engine.go, settleRunUser), that user's
// number has no entry in the image's passwd, so `whoami`, `id -un` and every
// program that asks who it is fail there. The image cannot carry the entry: it
// is one image for every account, and its root is read-only. So the image's
// own passwd and group, read once by the container check, are written out with
// the image's "sandbox" account under the run user's numbers, and those two
// files are mounted read-only over /etc/passwd and /etc/group. Inside the
// container the command is "sandbox" with HOME /home/sandbox, as it is on
// every other engine, and the person's own name never enters the container.

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

const (
	// sandboxUserName is the image's own account (container_image.go).
	sandboxUserName = "sandbox"

	passwdInContainer = "/etc/passwd"
	groupInContainer  = "/etc/group"

	// maxIDFileBytes bounds a passwd or group taken from an image: far more
	// than the image's own, far less than something worth mounting.
	maxIDFileBytes = 64 << 10

	// idFilesPasswdMarker and idFilesGroupMarker are the lines the container
	// check prints before the image's passwd and its group.
	idFilesPasswdMarker = "tenant-passwd-file:"
	idFilesGroupMarker  = "tenant-group-file:"
	// idFilesGIDMapMarker is the line before the container's gid map, which
	// the same check prints last (container_idmap.go reads it).
	idFilesGIDMapMarker = "tenant-gid-map:"
)

// splitIDFiles cuts a check container's output into the check's own lines and
// the passwd, the group and the gid map that follow their markers. Output with
// no markers is all the check's.
func splitIDFiles(out string) (check, passwd, group, gidMap string) {
	part := &check
	var b strings.Builder
	flush := func() { *part = b.String(); b.Reset() }
	for _, line := range strings.SplitAfter(strings.ReplaceAll(out, "\r\n", "\n"), "\n") {
		switch strings.TrimSpace(line) {
		case idFilesPasswdMarker:
			flush()
			part = &passwd
		case idFilesGroupMarker:
			flush()
			part = &group
		case idFilesGIDMapMarker:
			flush()
			part = &gidMap
		default:
			b.WriteString(line)
		}
	}
	flush()
	return check, passwd, group, gidMap
}

// sandboxIDFiles is the image's passwd and group with its sandbox account
// under the run user's numbers. Any other entry with one of those numbers is
// dropped, so the number has one name: where the run user is the mapped uid 0
// of a rootless engine, that is the image's "root" line, and the command is
// "sandbox" there too.
func sandboxIDFiles(passwd, group string, id runIdentity) (p, g []byte, err error) {
	uid, gid, err := id.ids()
	if err != nil {
		return nil, nil, err
	}
	// passwd: name:password:uid:gid:comment:home:shell
	if p, err = renumberIDFile(passwd, "passwd", 7, uid, func(f []string) { f[2], f[3] = uid, gid }); err != nil {
		return nil, nil, err
	}
	// group: name:password:gid:members
	if g, err = renumberIDFile(group, "group", 4, gid, func(f []string) { f[2] = gid }); err != nil {
		return nil, nil, err
	}
	return p, g, nil
}

// renumberIDFile rewrites one colon-separated id file of the image: the
// sandbox account's line through set, every other line as it is, except one
// whose number (its third field) is id, which is left out.
func renumberIDFile(text, what string, fields int, id string, set func([]string)) ([]byte, error) {
	if len(text) > maxIDFileBytes {
		return nil, fmt.Errorf("the image's %s is over %d bytes", what, maxIDFileBytes)
	}
	var out strings.Builder
	found := false
	for _, line := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		if line == "" {
			continue
		}
		if strings.ContainsAny(line, "\x00\r") {
			return nil, fmt.Errorf("the image's %s has a control character in a line", what)
		}
		f := strings.Split(line, ":")
		if len(f) != fields {
			return nil, fmt.Errorf("the image's %s has a line of %d fields, not %d", what, len(f), fields)
		}
		switch {
		case f[0] == sandboxUserName:
			if found {
				return nil, fmt.Errorf("the image's %s names %s twice", what, sandboxUserName)
			}
			found = true
			set(f)
		case f[2] == id:
			continue
		}
		out.WriteString(strings.Join(f, ":"))
		out.WriteByte('\n')
	}
	if !found {
		return nil, fmt.Errorf("the image's %s has no %s account", what, sandboxUserName)
	}
	return []byte(out.String()), nil
}

// idFilesDir is where the two files are kept: this user's cache folder, beside
// the job supervisor. A variable so tests can use a folder of their own.
var idFilesDir = func() (string, error) {
	cache, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(cache, "tenant", "sandbox-id"), nil
}

// idFileMounts writes the two files for a run user from the image's passwd and
// group, and returns them as read-only mounts over the image's own. Each file
// is named by its contents, so every account, and every image, has its own.
func idFileMounts(passwd, group string, id runIdentity) ([]mount, error) {
	p, g, err := sandboxIDFiles(passwd, group, id)
	if err != nil {
		return nil, err
	}
	dir, err := idFilesDir()
	if err != nil {
		return nil, fmt.Errorf("no cache folder: %w", err)
	}
	var mounts []mount
	for _, f := range []struct {
		name, ctr string
		data      []byte
	}{{"passwd", passwdInContainer, p}, {"group", groupInContainer, g}} {
		sum := sha256.Sum256(f.data)
		path, err := writeExactFile(dir, fmt.Sprintf("%s-%x", f.name, sum[:8]), f.data, 0o444)
		if err != nil {
			return nil, err
		}
		m, err := containerMount(path, true)
		if err != nil {
			return nil, err
		}
		m.ctr = f.ctr
		mounts = append(mounts, m)
	}
	return mounts, nil
}

// writeExactFile makes dir/name hold exactly data, with mode, and returns its
// path. A file already there with other contents is replaced, never used: the
// file is about to be mounted into a container. dir is made for its owner
// alone, so nobody else can put a file there.
func writeExactFile(dir, name string, data []byte, mode os.FileMode) (string, error) {
	sum := sha256.Sum256(data)
	path := filepath.Join(dir, name)
	if got, err := os.ReadFile(path); err == nil && sha256.Sum256(got) == sum {
		return path, nil
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("its folder: %w", err)
	}
	f, err := os.CreateTemp(dir, name+".*.tmp")
	if err != nil {
		return "", err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	if _, err := f.Write(data); err != nil {
		f.Close()
		return "", err
	}
	if err := f.Close(); err != nil {
		return "", err
	}
	if err := os.Chmod(tmp, mode); err != nil {
		return "", err
	}
	if runtime.GOOS == "windows" {
		_ = os.Remove(path) // Windows does not rename over a file
	}
	if err := os.Rename(tmp, path); err != nil {
		return "", err
	}
	if got, err := os.ReadFile(path); err != nil || sha256.Sum256(got) != sum {
		return "", fmt.Errorf("%s does not hold what was written", path)
	}
	return path, nil
}
