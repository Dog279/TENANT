package sandbox

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
)

func GiveScratch(b Backend, dir string) error {
	if g, ok := b.(interface{ giveScratch(string) error }); ok {
		return g.giveScratch(dir)
	}
	return nil
}

func (b *containerBackend) giveScratch(dir string) error {
	if os.Geteuid() != 0 {
		return nil
	}
	return filepath.WalkDir(dir, func(p string, _ fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		return os.Lchown(p, sandboxUID, sandboxUID)
	})
}

type folderOwner struct {
	uid, gid uint64
	mode     os.FileMode
	acl      bool
}

func (o folderOwner) lets(uid, gid uint64) bool {
	const need = 0o3
	switch perm := uint32(o.mode.Perm()); {
	case uid == o.uid:
		return perm>>6&need == need
	case gid == o.gid:
		return perm>>3&need == need
	default:
		return perm&need == need
	}
}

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

func shellQuote(s string) string {
	if s != "" && strings.IndexFunc(s, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("/._-+:@%", r))
	}) < 0 {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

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
		gidMap = c.uidMap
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
