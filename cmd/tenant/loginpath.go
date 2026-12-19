package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"tenant/internal/procprotect"
)

func fillLoginPath() {
	if runtime.GOOS != "darwin" {
		return
	}
	dirs := filepath.SplitList(os.Getenv("PATH"))
	if out, err := procprotect.Output(exec.Command("/usr/libexec/path_helper", "-s")); err == nil {
		if _, v, ok := strings.Cut(string(out), `PATH="`); ok {
			v, _, _ = strings.Cut(v, `"`)
			dirs = append(dirs, filepath.SplitList(v)...)
		}
	}
	for _, d := range []string{"/opt/homebrew/bin", "/opt/homebrew/sbin", "/usr/local/bin"} {
		if st, err := os.Stat(d); err == nil && st.IsDir() {
			dirs = append(dirs, d)
		}
	}
	var path []string
	for _, d := range dirs {
		if d != "" && !slices.Contains(path, d) {
			path = append(path, d)
		}
	}
	_ = os.Setenv("PATH", strings.Join(path, string(os.PathListSeparator)))
}
