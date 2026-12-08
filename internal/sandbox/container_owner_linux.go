//go:build linux

package sandbox

import (
	"errors"
	"fmt"
	"os"
	"syscall"
)

// statFolderOwner reads who owns dir and whether it has an access control
// list (the system.posix_acl_access attribute; its absence, or a filesystem
// without attributes, is "no list").
func statFolderOwner(dir string) (folderOwner, error) {
	fi, err := os.Stat(dir)
	if err != nil {
		return folderOwner{}, err
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return folderOwner{}, fmt.Errorf("no owner for %s", dir)
	}
	o := folderOwner{uid: uint64(st.Uid), gid: uint64(st.Gid), mode: fi.Mode()}
	if n, err := syscall.Getxattr(dir, "system.posix_acl_access", nil); err == nil && n > 0 {
		o.acl = true
	} else if err != nil && !errors.Is(err, syscall.ENODATA) && !errors.Is(err, syscall.ENOTSUP) {
		o.acl = true // cannot tell: say nothing rather than something wrong
	}
	return o, nil
}
