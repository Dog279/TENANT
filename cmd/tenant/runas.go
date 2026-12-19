package main

import (
	"os/user"
	"strings"
)

func runAs() string {
	u, err := user.Current()
	if err != nil {
		return ""
	}
	return u.Username
}

func runAsService() bool {
	u, err := user.Current()
	if err != nil {
		return true
	}
	return isServiceAccount(u.Uid) || isServiceAccount(u.Username)
}

func isServiceAccount(u string) bool {
	name := strings.ToUpper(strings.TrimSpace(u))
	name = strings.TrimPrefix(name, `NT AUTHORITY\`)
	switch name {
	case "SYSTEM", "LOCAL SERVICE", "NETWORK SERVICE", "S-1-5-18", "S-1-5-19", "S-1-5-20":
		return true
	}
	return false
}
