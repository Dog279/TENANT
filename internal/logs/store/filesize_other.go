//go:build !windows

package store

import "os"

// fileSize stats by path, never through a descriptor of its own: closing any
// descriptor of a file drops every POSIX lock this process holds on it, and
// the file is a database SQLite has open here (TEN-701).
func fileSize(path string) (int64, error) {
	fi, err := os.Stat(path)
	if err != nil {
		return 0, err
	}
	return fi.Size(), nil
}
