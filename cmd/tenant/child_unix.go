//go:build !windows

package main

// child_unix.go (TEN-531): what `tenant child install --system` needs from
// Linux and macOS: who is root, which unit files start the child, and the
// two checks that make "runs as root" safe to offer.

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

// childElevated reports whether this command runs as root. Tests swap it.
var childElevated = func() bool { return os.Geteuid() == 0 }

// childUnitFiles are the unit files that start the fleet child in dir, as
// one account's and as the machine's. A child's file tools never write them.
func childUnitFiles(dir string) []string {
	var out []string
	for _, system := range []bool{false, true} {
		if s, err := childSpecFor(runtime.GOOS, "", dir, system); err == nil {
			out = append(out, s.unitPath())
		}
	}
	return out
}

// sealSystemChild checks that the files of a --system child are its
// account's alone: every one of them owned by the account installing them,
// which is root, and closed to group and world. They are written that way
// (internal/secrets); this is the look before the service first starts.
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

// sealSystemParent has nothing to do here: the folder above a --system
// child's is /etc or /Library/Application Support, which only root can write
// (on Windows it is ProgramData, which every account can).
func sealSystemParent(string) error { return nil }

// checkSystemParent has nothing to look at here, for the same reason.
func checkSystemParent(string) error { return nil }

// childExeSafe refuses a binary that an account other than root could
// replace: the service would run whatever was put there, as root. The file
// and every directory above it must be root's and closed to writing by
// group and world.
func childExeSafe(exe string) error {
	for p := exe; ; p = filepath.Dir(p) {
		info, err := os.Stat(p)
		if err != nil {
			return err
		}
		st, _ := info.Sys().(*syscall.Stat_t)
		// A sticky directory (/tmp) lets nobody replace another's file, but
		// nothing that runs as root belongs under one.
		if st == nil || st.Uid != 0 || info.Mode().Perm()&0o022 != 0 {
			return fmt.Errorf("%s can be changed by an account other than root, and the child runs this binary as root at every boot; "+
				"install it where only root can write (/usr/local/bin) and run it from there", p)
		}
		if p == filepath.Dir(p) {
			return nil
		}
	}
}

// readAccountDatabase is the machine's list of accounts with their homes:
// /etc/passwd, and on macOS, where that file does not hold the accounts,
// what the directory service says.
// ponytail: local accounts only. An account from LDAP or SSSD whose home is
// not under /home is not found; `getent passwd` would be a process on every
// call and lists none of them by default either. Ask the directory when a
// site with such homes needs it; until then secret_paths covers one.
func readAccountDatabase() string {
	if runtime.GOOS == "darwin" {
		return directoryHomes()
	}
	b, _ := os.ReadFile("/etc/passwd")
	return string(b)
}

// directoryHomes asks macOS's directory service for the home of every local
// account. dscl is a command-line program: it shows no window. A directory
// service that has not answered in two seconds gives nothing, not the part
// of the list it got to, and the last full answer stays in use (accountDB).
// Its own function, so a test runs it where there is no dscl too.
func directoryHomes() string {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	out, err := procprotect.Output(exec.CommandContext(ctx, "/usr/bin/dscl", ".", "-list", "/Users", "NFSHomeDirectory"))
	if err != nil {
		return ""
	}
	return string(out)
}
