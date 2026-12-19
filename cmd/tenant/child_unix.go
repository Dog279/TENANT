//go:build !windows

package main

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"syscall"
	"time"

	"tenant/internal/procprotect"
)

var childElevated = func() bool { return os.Geteuid() == 0 }

func childUnitFiles(dir string) []string {
	var out []string
	for _, system := range []bool{false, true} {
		if s, err := childSpecFor(runtime.GOOS, "", dir, system); err == nil {
			out = append(out, s.unitPath())
		}
	}
	return out
}

func sealSystemChild(paths ...string) error {
	me := uint32(os.Geteuid())
	for _, root := range paths {
		err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			info, err := d.Info()
			if err != nil {
				return err
			}
			if st, ok := info.Sys().(*syscall.Stat_t); ok && st.Uid != me {
				return fmt.Errorf("%s belongs to another account (uid %d)", p, st.Uid)
			}
			if info.Mode().Perm()&0o077 != 0 {
				return fmt.Errorf("%s is open to other accounts (mode %04o)", p, info.Mode().Perm())
			}
			return nil
		})
		if err != nil {
			return err
		}
	}
	return nil
}

func sealSystemParent(string) error { return nil }

func checkSystemParent(string) error { return nil }

func childExeSafe(exe string) error {
	for p := exe; ; p = filepath.Dir(p) {
		info, err := os.Stat(p)
		if err != nil {
			return err
		}
		st, _ := info.Sys().(*syscall.Stat_t)
		if st == nil || st.Uid != 0 || info.Mode().Perm()&0o022 != 0 {
			return fmt.Errorf("%s can be changed by an account other than root, and the child runs this binary as root at every boot; "+
				"install it where only root can write (/usr/local/bin) and run it from there", p)
		}
		if p == filepath.Dir(p) {
			return nil
		}
	}
}

func readAccountDatabase() string {
	if runtime.GOOS == "darwin" {
		return directoryHomes()
	}
	b, _ := os.ReadFile("/etc/passwd")
	return string(b)
}

func directoryHomes() string {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	out, err := procprotect.Output(exec.CommandContext(ctx, "/usr/bin/dscl", ".", "-list", "/Users", "NFSHomeDirectory"))
	if err != nil {
		return ""
	}
	return string(out)
}
