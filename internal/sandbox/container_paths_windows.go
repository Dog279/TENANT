//go:build windows

package sandbox

import (
	"fmt"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

func desktopVersionOS() string { return desktopVersion() }

func desktopVersion() string {
	for _, root := range []registry.Key{registry.CURRENT_USER, registry.LOCAL_MACHINE} {
		k, err := registry.OpenKey(root, `SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall\Docker Desktop`, registry.QUERY_VALUE|registry.WOW64_64KEY)
		if err != nil {
			continue
		}
		v, _, err := k.GetStringValue("DisplayVersion")
		k.Close()
		if err == nil && v != "" {
			return v
		}
	}
	return ""
}

func containerAlias(string, mount) (mount, bool) { return mount{}, false }

func containerMount(hostPath string, ro bool) (mount, error) {
	if hostPath == "" {
		return mount{}, fmt.Errorf("empty path")
	}
	for _, comp := range strings.FieldsFunc(hostPath, func(r rune) bool { return r == '\\' || r == '/' }) {
		if comp == "." || comp == ".." {
			continue
		}
		if strings.HasSuffix(comp, ".") || strings.HasSuffix(comp, " ") {
			return mount{}, fmt.Errorf("a trailing dot or space is not allowed in %q", comp)
		}
	}
	abs, err := filepath.Abs(hostPath)
	if err != nil {
		return mount{}, fmt.Errorf("resolve: %w", err)
	}
	abs = filepath.Clean(abs)

	if strings.HasPrefix(abs, `\\`) {
		return mount{}, fmt.Errorf("UNC and device paths are not allowed as a mount source: %q", abs)
	}
	vol := filepath.VolumeName(abs)
	if !(len(vol) == 2 && vol[1] == ':') {
		return mount{}, fmt.Errorf("a mount source must be a drive path like C:\\...: %q", abs)
	}
	if strings.Contains(abs[len(vol):], ":") {
		return mount{}, fmt.Errorf("alternate data streams are not allowed: %q", abs)
	}

	if err := rejectReparseWindows(abs, vol); err != nil {
		return mount{}, err
	}

	abs = longPathWindows(abs)

	return mount{host: abs, ctr: containerDest(abs, "windows"), ro: ro}, nil
}

func rejectReparseWindows(abs, vol string) error {
	rest := strings.TrimPrefix(abs, vol)
	rest = strings.TrimPrefix(rest, `\`)
	cur := vol + `\`
	comps := strings.Split(rest, `\`)
	for i, comp := range comps {
		if comp == "" {
			continue
		}
		cur = filepath.Join(cur, comp)
		attrs, err := fileAttributes(cur)
		if err != nil {
			return nil
		}
		if attrs&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
			return fmt.Errorf("a junction or symlink in the path is not allowed as a mount source: %q", cur)
		}
		if i < len(comps)-1 && attrs&windows.FILE_ATTRIBUTE_DIRECTORY == 0 {
			return fmt.Errorf("%q is not a directory", cur)
		}
	}
	return nil
}

func longPathWindows(abs string) string {
	var tail []string
	cur := abs
	for {
		if long, err := getLongPathName(cur); err == nil && long != "" {
			return filepath.Join(append([]string{long}, tail...)...)
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return abs
		}
		tail = append([]string{filepath.Base(cur)}, tail...)
		cur = parent
	}
}

func getLongPathName(p string) (string, error) {
	p16, err := windows.UTF16PtrFromString(p)
	if err != nil {
		return "", err
	}
	buf := make([]uint16, windows.MAX_LONG_PATH)
	n, err := windows.GetLongPathName(p16, &buf[0], uint32(len(buf)))
	if err != nil {
		return "", err
	}
	if n == 0 || int(n) > len(buf) {
		return "", fmt.Errorf("GetLongPathName: bad length %d", n)
	}
	return windows.UTF16ToString(buf[:n]), nil
}

func fileAttributes(p string) (uint32, error) {
	p16, err := windows.UTF16PtrFromString(p)
	if err != nil {
		return 0, err
	}
	attrs, err := windows.GetFileAttributes(p16)
	if err != nil {
		return 0, err
	}
	return attrs, nil
}
