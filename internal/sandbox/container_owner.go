package sandbox

// container_owner.go: folders and who owns them, on an engine where that
// matters (a Docker Engine on the machine itself: a file keeps its owner
// inside a container).
//
// Two things follow from a command running as another user than the one who
// owns a folder. A folder Tenant makes for a command (a scratch work folder, a
// trial run's, the self test's) is handed to the command's user where Tenant
// can do that, which is when Tenant is root (GiveScratch). And a folder the
// operator named is never touched: when a command fails there with
// "permission denied", the run says whose folder it is and how to open it
// (ownerNote), because that is the folder's own permissions and not something
// the sandbox refused or an approval can change.

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
)

// GiveScratch hands dir, a folder Tenant itself just made for a sandboxed
// command, and what is in it, to the user b's commands run as. It does
// something only for a backend whose commands are another user than Tenant
// (the container's) and only where Tenant can give a folder away (it is
// root): without it the image's user could not write a folder root made. Never
// call it on a folder that was there before: Tenant does not change who owns
// a person's files.
func GiveScratch(b Backend, dir string) error {
	if g, ok := b.(interface{ giveScratch(string) error }); ok {
		return g.giveScratch(dir)
	}
	return nil
}

func (b *containerBackend) giveScratch(dir string) error {
	if os.Geteuid() != 0 {
		return nil // nobody but root can give a folder away; the container check settles the run user
	}
	return filepath.WalkDir(dir, func(p string, _ fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		return os.Lchown(p, sandboxUID, sandboxUID)
	})
}

// folderOwner is who owns a folder on this machine and what its mode lets
// them do. acl says the folder has an access control list, which can let in a
// user the mode does not.
type folderOwner struct {
	uid, gid uint64
	mode     os.FileMode
	acl      bool
}

// lets reports whether the folder's mode lets uid:gid create a file in it.
func (o folderOwner) lets(uid, gid uint64) bool {
	const need = 0o3 // write and search
	switch perm := uint32(o.mode.Perm()); {
	case uid == o.uid:
		return perm>>6&need == need
	case gid == o.gid:
		return perm>>3&need == need
	default:
		return perm&need == need
	}
}

// ownerNoteFor is the note for a command that ran as run (uid:gid inside the
// container, which is hostUID:hostGID on this machine) and was refused by
// permissions, when dir is a folder it was given to write and the folder's
// mode does not let that user write. "" when the mode does, or the folder has
// an access control list, which this does not read.
func ownerNoteFor(dir string, o folderOwner, run string, hostUID, hostGID uint64) string {
	if o.acl || o.lets(hostUID, hostGID) {
		return ""
	}
	who := "uid:gid " + run
	if in, _, _ := strings.Cut(run, ":"); in != strconv.FormatUint(hostUID, 10) {
		who += " inside the container, which is uid " + strconv.FormatUint(hostUID, 10) + " on this machine"
	}
	return fmt.Sprintf("the command ran as %s, and %s belongs to uid:gid %d:%d with mode %04o, which does not let that user write there. "+
		"These are the folder's own permissions, not the sandbox: no approval changes them. To let sandboxed commands write there, give that user access: "+
		"`setfacl -R -m u:%d:rwX %s` (and `setfacl -R -d -m u:%d:rwX %s` for files made there later; setfacl is in the `acl` package), "+
		"or make the folder that user's: `chown -R %d %s`",
		who, dir, o.uid, o.gid, uint32(o.mode.Perm()), hostUID, shellQuote(dir), hostUID, shellQuote(dir), hostUID, shellQuote(dir))
}

// shellQuote quotes a path for a POSIX shell line a person will paste.
func shellQuote(s string) string {
	if s != "" && strings.IndexFunc(s, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("/._-+:@%", r))
	}) < 0 {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// ownerNote is ownerNoteFor for the first folder of spec's that the command
// could write by the sandbox's rules and not by the folder's own. It speaks
// only on Linux, against an engine on this machine that is not Docker Desktop
// (which shares a folder with any user), and only from what the container
// check learned about how ids inside map to ids here.
func (b *containerBackend) ownerNote(spec containerSpec) string {
	if runtime.GOOS != "linux" {
		return ""
	}
	f, _, ok := b.cache.cached()
	if !ok || f == nil || f.desktop != "" || strings.Contains(f.engine.OperatingSystem, "Docker Desktop") {
		return ""
	}
	c := b.cache.lastCheck()
	if c == nil || len(c.uidMap) == 0 {
		return ""
	}
	id := runIdentity{user: spec.user, root: spec.root}
	uid, gid, err := id.ids()
	if err != nil {
		return ""
	}
	inUID, _ := strconv.ParseUint(uid, 10, 32)
	inGID, _ := strconv.ParseUint(gid, 10, 32)
	gidMap := c.gidMap
	if len(gidMap) == 0 {
		gidMap = c.uidMap // the check as the image's user reads one map; engines write both alike
	}
	hostUID, ok1 := outsideID(c.uidMap, inUID)
	hostGID, ok2 := outsideID(gidMap, inGID)
	if !ok1 || !ok2 {
		return ""
	}
	for _, m := range append([]mount{spec.work}, spec.mounts...) {
		if m.ro || m.host == "" {
			continue
		}
		o, err := statFolderOwner(m.host)
		if err != nil {
			continue
		}
		if n := ownerNoteFor(m.host, o, uid+":"+gid, hostUID, hostGID); n != "" {
			return n
		}
	}
	return ""
}
