package store

import "os"

// fileSize stats through a handle: on Windows a directory listing reports a
// stale size for a file another handle has open, which SQLite's always are.
// Closing the handle drops nobody's lock there: Windows locks belong to a
// handle.
func fileSize(path string) (int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return 0, err
	}
	return fi.Size(), nil
}
