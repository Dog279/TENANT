package osys

import "syscall"

func automounted(dir string) bool {
	var st syscall.Statfs_t
	if err := syscall.Statfs(dir, &st); err != nil {
		return false
	}
	kind := make([]byte, 0, len(st.Fstypename))
	for _, ch := range st.Fstypename {
		if ch == 0 {
			break
		}
		kind = append(kind, byte(ch))
	}
	return string(kind) == "autofs"
}
