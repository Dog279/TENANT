package sandbox

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

const (
	sandboxUserName = "sandbox"

	passwdInContainer = "/etc/passwd"
	groupInContainer  = "/etc/group"

	maxIDFileBytes = 64 << 10

	idFilesPasswdMarker = "tenant-passwd-file:"
	idFilesGroupMarker  = "tenant-group-file:"
	idFilesGIDMapMarker = "tenant-gid-map:"
)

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

func sandboxIDFiles(passwd, group string, id runIdentity) (p, g []byte, err error) {
	uid, gid, err := id.ids()
	if err != nil {
		return nil, nil, err
	}
	if p, err = renumberIDFile(passwd, "passwd", 7, uid, func(f []string) { f[2], f[3] = uid, gid }); err != nil {
		return nil, nil, err
	}
	if g, err = renumberIDFile(group, "group", 4, gid, func(f []string) { f[2] = gid }); err != nil {
		return nil, nil, err
	}
	return p, g, nil
}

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

var idFilesDir = func() (string, error) {
	cache, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(cache, "tenant", "sandbox-id"), nil
}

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
		_ = os.Remove(path)
	}
	if err := os.Rename(tmp, path); err != nil {
		return "", err
	}
	if got, err := os.ReadFile(path); err != nil || sha256.Sum256(got) != sum {
		return "", fmt.Errorf("%s does not hold what was written", path)
	}
	return path, nil
}
