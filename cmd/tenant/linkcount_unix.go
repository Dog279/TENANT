//go:build unix

package main

import (
	"fmt"
	"os"
	"syscall"
)

func linkCount(f *os.File) (uint64, error) {
	fi, err := f.Stat()
	if err != nil {
		return 0, err
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, fmt.Errorf("no link count for %s", f.Name())
	}
	return uint64(st.Nlink), nil
}
