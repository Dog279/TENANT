package main

import (
	"context"
	"os"
	"path/filepath"
	"time"
)

func sweepChromeProfiles(tmp string, inUse func(dir string) bool) int {
	dirs, _ := filepath.Glob(filepath.Join(tmp, "chromedp-runner*"))
	n := 0
	for _, d := range dirs {
		fi, err := os.Stat(d)
		if err != nil || !fi.IsDir() || time.Since(fi.ModTime()) < 2*time.Minute || inUse(d) {
			continue
		}
		if os.RemoveAll(d) == nil {
			n++
		}
	}
	if n > 0 {
		sysChromeProfilesSwept.Log(context.Background(), "n", n, "dir", tmp)
	}
	return n
}
