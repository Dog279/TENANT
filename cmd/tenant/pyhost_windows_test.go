//go:build windows

package main

// pyhost_windows_test.go: which programs named python are Python on Windows
// (pyhost_windows.go), and a Job Object surface's background commands
// (TEN-575).

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf16"

	"tenant/internal/plugins/osys"
	"tenant/internal/sandbox"
)

// aliasData is an app execution alias's reparse data as Windows lays it out.
func aliasData(tag uint32, fields ...string) []byte {
	var body []byte
	body = binary.LittleEndian.AppendUint32(body, 3) // the format's version
	for _, f := range fields {
		for _, u := range utf16.Encode([]rune(f)) {
			body = binary.LittleEndian.AppendUint16(body, u)
		}
		body = append(body, 0, 0)
	}
	buf := binary.LittleEndian.AppendUint32(nil, tag)
	buf = binary.LittleEndian.AppendUint16(buf, uint16(len(body)))
	buf = append(buf, 0, 0)
	return append(buf, body...)
}

func TestAppExecAliasPackage(t *testing.T) {
	standIn := aliasData(reparseTagAppExecLink,
		"Microsoft.DesktopAppInstaller_8wekyb3d8bbwe",
		"Microsoft.DesktopAppInstaller_8wekyb3d8bbwe!PythonRedirector",
		`C:\Program Files\WindowsApps\Microsoft.DesktopAppInstaller_1.29.380.0_x64__8wekyb3d8bbwe\AppInstallerPythonRedirector.exe`, "0")
	storePython := aliasData(reparseTagAppExecLink,
		"PythonSoftwareFoundation.Python.3.11_qbz5n2kfra8p0",
		"PythonSoftwareFoundation.Python.3.11_qbz5n2kfra8p0!Python",
		`C:\Program Files\WindowsApps\PythonSoftwareFoundation.Python.3.11_3.11.2544.0_x64__qbz5n2kfra8p0\python3.11.exe`, "0")
	const symlinkTag = 0xA000000C
	for _, tc := range []struct {
		name string
		buf  []byte
		want string
	}{
		{"App Installer's stand-in", standIn, "Microsoft.DesktopAppInstaller_8wekyb3d8bbwe"},
		{"the Store's Python", storePython, "PythonSoftwareFoundation.Python.3.11_qbz5n2kfra8p0"},
		{"a symlink", aliasData(symlinkTag, "Microsoft.DesktopAppInstaller_8wekyb3d8bbwe"), ""},
		{"cut short", standIn[:10], ""},
		{"a length past the data", append(append([]byte{}, standIn[:4]...), 0xff, 0xff, 0, 0, 3, 0, 0, 0, 'M', 0), "M"},
		{"nothing", nil, ""},
	} {
		if got := appExecAliasPackage(tc.buf); got != tc.want {
			t.Errorf("%s: package %q, want %q", tc.name, got, tc.want)
		}
	}
	if !strings.HasPrefix(appExecAliasPackage(standIn), appInstallerFamily) || strings.HasPrefix(appExecAliasPackage(storePython), appInstallerFamily) {
		t.Error("the stand-in and the Store's Python are not told apart")
	}
}

// Against this machine's own aliases. winget is App Installer's, as the
// stand-ins are, so the reading of a real alias is proved on any Windows that
// has it; an ordinary program and a missing one are never ruled out.
func TestNotPythonOnThisMachine(t *testing.T) {
	if notPython(os.Args[0]) {
		t.Error("an ordinary program was taken for App Installer's stand-in")
	}
	if notPython(filepath.Join(t.TempDir(), "python.exe")) {
		t.Error("a missing file was taken for App Installer's stand-in")
	}
	winget := filepath.Join(os.Getenv("LOCALAPPDATA"), "Microsoft", "WindowsApps", "winget.exe")
	if _, err := os.Lstat(winget); err != nil {
		t.Skipf("no App Installer alias to read here: %v", err)
	}
	if !notPython(winget) {
		t.Errorf("%s is App Installer's alias and was not recognised as one", winget)
	}
}

// What hostPython settles on here really is Python 3.
func TestHostPythonIsPython(t *testing.T) {
	argv, err := hostPython()
	if err != nil {
		t.Skip("no Python on this machine")
	}
	out, err := exec.Command(argv[0], append(argv[1:], "-I", "-c", "import sys; print(sys.version_info[0])")...).Output()
	if err != nil || strings.TrimSpace(string(out)) != "3" {
		t.Fatalf("%v answered %q, %v", argv, out, err)
	}
}

// TEN-575: on a surface whose commands run in a Job Object, background: true
// runs the command as a job under that backend, with its limits, while its
// foreground commands keep the runner; a model-chosen work dir is refused
// there as the runner refuses it.
func TestProfileStarterRunsJobObjectJobsOnlyWhenAskedFor(t *testing.T) {
	p := execProfile{Backend: "jobobject", Policy: sandbox.Policy{Enforce: true, WorkDir: t.TempDir()}}
	start := profileStarter(func(context.Context) (execProfile, string, error) { return p, "local", nil })
	var log bytes.Buffer
	if _, err := start(context.Background(), "echo hi", &log); !errors.Is(err, osys.ErrNoBackground) {
		t.Fatalf("a foreground command on a Job Object surface was started, not left to the runner: %v", err)
	}
	proc, err := start(osys.AsBackground(context.Background()), "echo in-the-job", &log)
	if err != nil {
		t.Fatalf("background on a Job Object surface: %v", err)
	}
	out, _ := io.ReadAll(proc.Stdout())
	if err := proc.Wait(); err != nil || !strings.Contains(string(out), "in-the-job") {
		t.Fatalf("the job: %q %v (stderr %q)", out, err, log.String())
	}
	ctx := osys.WithWorkDir(osys.AsBackground(context.Background()), t.TempDir())
	if _, err := start(ctx, "echo hi", &log); err == nil || !strings.Contains(err.Error(), "cd inside the command") {
		t.Fatalf("a model-chosen work dir on a Job Object surface: %v", err)
	}
}
