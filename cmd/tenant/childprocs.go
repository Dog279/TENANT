package main

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"time"

	"tenant/internal/sandbox"
)

func closedBrowser(dataDir string) func() (string, int, error) {
	if runtime.GOOS != "darwin" {
		return nil
	}
	return func() (string, int, error) {
		parent := closedParent(dataDir, "browser")
		if parent == "" {
			return "", 0, errors.New("no data folder for the browser's profile")
		}
		if err := os.MkdirAll(parent, 0o700); err != nil {
			return "", 0, err
		}
		sweepChromeProfiles(parent, chromeHoldsProfile)
		port, err := freeBrowserPort(sandbox.BrowserPorts())
		if err != nil {
			return "", 0, err
		}
		profile, err := os.MkdirTemp(parent, "chromedp-runner")
		return profile, port, err
	}
}

func closedPorts() []int {
	if runtime.GOOS != "darwin" {
		return nil
	}
	return sandbox.BrowserPorts()
}

func freeBrowserPort(ports []int) (int, error) {
	for _, i := range rand.Perm(len(ports)) {
		ln, err := net.Listen("tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(ports[i])))
		if err != nil {
			continue
		}
		if err := ln.Close(); err != nil {
			return 0, err
		}
		return ports[i], nil
	}
	return 0, fmt.Errorf("every port kept for Tenant's browser (%d to %d) is in use on this computer", ports[0], ports[len(ports)-1])
}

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
