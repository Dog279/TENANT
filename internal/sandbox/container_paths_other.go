//go:build !windows

package sandbox

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

func desktopVersionOS() string { return "" }

func containerMount(hostPath string, ro bool) (mount, error) {
	if hostPath == "" {
		return mount{}, fmt.Errorf("empty path")
	}
	abs, err := filepath.Abs(hostPath)
	if err != nil {
		return mount{}, fmt.Errorf("resolve: %w", err)
	}
	abs = filepath.Clean(abs)

	resolved, err := resolveExisting(abs)
	if err != nil {
		return mount{}, err
	}
	if strings.ContainsAny(resolved, "\x00\n\r") {
		return mount{}, fmt.Errorf("path contains a control character: %q", resolved)
	}
	if fi, err := os.Lstat(resolved); err == nil {
		if fi.Mode()&(os.ModeSocket|os.ModeNamedPipe|os.ModeDevice|os.ModeCharDevice) != 0 {
			return mount{}, fmt.Errorf("a socket, pipe or device is not allowed as a mount source: %q", resolved)
		}
	}
	return mount{host: resolved, ctr: containerDest(resolved, runtime.GOOS), ro: ro}, nil
}

func containerAlias(named string, m mount) (alias mount, ok bool) {
	abs, err := filepath.Abs(named)
	if err != nil {
		return mount{}, false
	}
	abs = filepath.Clean(abs)
	if abs == m.host || strings.ContainsAny(abs, "\x00\n\r") {
		return mount{}, false
	}
	return mount{host: m.host, ctr: containerDest(abs, runtime.GOOS), ro: m.ro}, true
}

func resolveExisting(p string) (string, error) {
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return r, nil
	}
	var tail []string
	cur := p
	for {
		parent := filepath.Dir(cur)
		tail = append([]string{filepath.Base(cur)}, tail...)
		if parent == cur {
			return p, nil
		}
		if r, err := filepath.EvalSymlinks(parent); err == nil {
			return filepath.Join(append([]string{r}, tail...)...), nil
		}
		cur = parent
	}
}
