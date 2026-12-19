//go:build !windows

package main

func watchSessionEnd(string, string, bool) (ending <-chan struct{}, err error) { return nil, nil }

func sessionEndFinished() {}

func runSessionWatcher() (was bool, code int) { return false, 0 }
