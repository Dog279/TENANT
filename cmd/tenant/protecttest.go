//go:build procprotecttest

package main

import (
	"bufio"
	"encoding/json"
	"io"
	"os"
	"strings"

	"tenant/internal/procprotect"
	"tenant/internal/version"
)

func init() {
	testBuildNote = "TEST BUILD (-tags procprotecttest): the environment can switch a process protection off. Never install it."
	if v := os.Getenv("TENANT_TEST_FORCE_FAIL"); v != "" {
		sessionHelperEnv = []string{"TENANT_TEST_FORCE_FAIL=" + v}
	}
	for _, kv := range strings.Split(os.Getenv("TENANT_TEST_FORCE_FAIL"), ";") {
		if id, reason, ok := strings.Cut(kv, "="); ok {
			procprotect.ForceFail(id, reason)
		}
	}
	if v := os.Getenv("TENANT_TEST_VERSION"); v != "" {
		version.Version = v
	}
	if path := os.Getenv("TENANT_TEST_SYSTEM_LOG"); path != "" {
		systemLog = func(msg string) error {
			f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
			if err != nil {
				return err
			}
			_, err = f.WriteString(msg + "\n")
			if cerr := f.Close(); err == nil {
				err = cerr
			}
			return err
		}
		openChildOSLog = func() (func(string) error, func(), error) { return systemLog, func() {}, nil }
	}
	if os.Getenv("TENANT_TEST_TERMINAL") == "1" {
		ackConsole = func() (*bufio.Reader, io.Writer, bool) { return bufio.NewReader(os.Stdin), os.Stderr, true }
		stderrAtTerminal = func() bool { return true }
	}
	if path := os.Getenv("TENANT_TEST_REPORT"); path != "" {
		afterProtect = func(r procprotect.Report) {
			b, _ := json.Marshal(r)
			_ = os.WriteFile(path, b, 0o600)
		}
	}
}
