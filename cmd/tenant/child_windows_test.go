//go:build windows

package main

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	"tenant/internal/fleet"
)

func childServiceSeams(t *testing.T) { taskFile(t) }

func childHelperSeams() {}

func fakeElevated(t *testing.T, yes bool) { elevated(t, yes) }

func hideWindow(c *exec.Cmd) {
	c.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NO_WINDOW}
}

func TestChildUnitWindows(t *testing.T) {
	dir := `C:\Users\Jane Doe\AppData\Roaming\tenant\child`
	user, err := childSpecFor("windows", `C:\Program Files\Tenant\tenant.exe`, dir, false)
	if err != nil {
		t.Fatal(err)
	}
	if want := "Scheduled task \\Tenant\\Child (at logon, as the current user)\n  \"C:\\Program Files\\Tenant\\tenant.exe\" child run --dir \"" + dir + "\" --hidden\n"; user.unitText() != want {
		t.Errorf("user unit:\n%s\nwant:\n%s", user.unitText(), want)
	}
	def := parseTask(t, user.taskXML(testSID))
	if def.Command != `C:\Program Files\Tenant\tenant.exe` || def.Arguments != `child run --dir "`+dir+`" --hidden` || def.User != testSID {
		t.Errorf("task: %+v", def)
	}
	if !strings.Contains(user.taskXML(testSID), "<Description>Tenant fleet child (tenant child run)</Description>") {
		t.Error("the task does not say it is a fleet child")
	}

	sysDir := `C:\ProgramData\tenant\child`
	sys, err := childSpecFor("windows", `C:\Program Files\Tenant\tenant.exe`, sysDir, true)
	if err != nil {
		t.Fatal(err)
	}
	if want := "Windows service TenantChild (automatic start, runs as SYSTEM)\n  \"C:\\Program Files\\Tenant\\tenant.exe\" child run --dir \"" + sysDir + "\"\n"; sys.unitText() != want {
		t.Errorf("system unit:\n%s\nwant:\n%s", sys.unitText(), want)
	}
	if got := windowsFixture(false).args(); got != userArgs {
		t.Errorf("serve's task now runs %q", got)
	}

	elevated(t, true)
	rec := &cmdRecorder{}
	rec.install(t)
	if err := sys.install(context.Background()); err != nil {
		t.Fatal(err)
	}
	cmdLine := `"C:\Program Files\Tenant\tenant.exe" child run --dir "` + sysDir + `"`
	rec.want(t,
		"sc create TenantChild binPath= "+cmdLine+" start= auto DisplayName= Tenant fleet child",
		"sc description TenantChild Tenant fleet child (tenant child run)",
		"sc failure TenantChild reset= 86400 actions= restart/10000/restart/60000/restart/300000",
		"sc failureflag TenantChild 1",
		"sc start TenantChild")
	rec.calls = nil
	if err := user.uninstall(context.Background()); err != nil {
		t.Fatal(err)
	}
	rec.want(t, `schtasks /End /TN \Tenant\Child`, `schtasks /Delete /F /TN \Tenant\Child`)
}

func sids(t *testing.T, path string) (names []string, protected bool) {
	t.Helper()
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatalf("read the access list of %s: %v", path, err)
	}
	control, _, err := sd.Control()
	if err != nil {
		t.Fatal(err)
	}
	dacl, _, err := sd.DACL()
	if err != nil || dacl == nil {
		t.Fatalf("%s has no access list: %v", path, err)
	}
	for i := uint32(0); i < uint32(dacl.AceCount); i++ {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(dacl, i, &ace); err != nil {
			t.Fatal(err)
		}
		if ace.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE {
			t.Errorf("%s: an entry of type %d", path, ace.Header.AceType)
		}
		if sid := (*windows.SID)(unsafe.Pointer(&ace.SidStart)).String(); !slices.Contains(names, sid) {
			names = append(names, sid)
		}
	}
	return names, control&windows.SE_DACL_PROTECTED != 0
}

func unseal(t *testing.T, root string) {
	t.Helper()
	me, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	open := func(p string) {
		acl, err := windows.ACLFromEntries([]windows.EXPLICIT_ACCESS{{
			AccessPermissions: windows.GENERIC_ALL, AccessMode: windows.SET_ACCESS, Inheritance: windows.SUB_CONTAINERS_AND_OBJECTS_INHERIT,
			Trustee: windows.TRUSTEE{TrusteeForm: windows.TRUSTEE_IS_SID, TrusteeValue: windows.TrusteeValueFromSID(me.User.Sid)},
		}}, nil)
		if err == nil {
			err = windows.SetNamedSecurityInfo(p, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION, nil, nil, acl, nil)
		}
		if err != nil {
			t.Logf("could not reopen %s: %v", p, err)
		}
	}
	_ = filepath.WalkDir(root, func(p string, _ os.DirEntry, _ error) error {
		open(p)
		return nil
	})
}

func TestChildInstallSystemWindows(t *testing.T) {
	if !windows.GetCurrentProcessToken().IsElevated() {
		t.Skip("needs administrator rights: the seal is real, and would lock this account out of the folder it tests")
	}
	m := newFleetMaster(t)
	root := realTemp(t)
	sysDir := filepath.Join(root, "ProgramData", "tenant", "child")
	prevDir, prevExe := childSystemDir, checkChildExe
	childSystemDir, checkChildExe = func() string { return sysDir }, func(string) error { return nil }
	t.Cleanup(func() { childSystemDir, checkChildExe = prevDir, prevExe })
	t.Cleanup(func() { unseal(t, filepath.Dir(sysDir)) })
	elevated(t, true)

	const system, admins = "S-1-5-18", "S-1-5-32-544"
	sealedAtStart := false
	rec := &cmdRecorder{reply: func(argv []string) (string, error) {
		if argv[0] == "sc" && argv[1] == "start" {
			sealedAtStart = true
			for _, p := range []string{filepath.Dir(sysDir), sysDir, fleet.ChildPath(sysDir), fleet.ChildIdentityPath(sysDir), childDataDir(sysDir)} {
				names, protected := sids(t, p)
				if !protected || len(names) != 2 || !slices.Contains(names, system) || !slices.Contains(names, admins) {
					sealedAtStart = false
					t.Errorf("when the service starts, %s is open to %v (closed to inheritance: %v); want SYSTEM and Administrators alone", p, names, protected)
				}
			}
		}
		return "", nil
	}}
	rec.install(t)
	var out bytes.Buffer
	err := childInstall(context.Background(), strings.NewReader(m.code("server")), &out, sysDir, childInstallOpts{system: true, ceiling: "full", sandbox: "host"})
	if err != nil {
		t.Fatalf("install --system: %v\n%s", err, out.String())
	}
	if !sealedAtStart {
		t.Error("the service was started before its files were checked, or never")
	}
	if len(rec.calls) == 0 || strings.Join(rec.calls[0][:3], " ") != "sc create TenantChild" || !strings.Contains(strings.Join(rec.calls[0], " "), `child run --dir "`+sysDir+`"`) {
		t.Errorf("the service manager was asked: %v", rec.calls)
	}
	if mach, err := m.store.ByName("server"); err != nil || mach.Reported.User != "SYSTEM" {
		t.Errorf("the master was told the machine runs as %q, %v", mach.Reported.User, err)
	}
	if windows.GetCurrentProcessToken().IsElevated() {
		if err := childPause(&out, sysDir, true); err != nil {
			t.Fatal(err)
		}
		if names, protected := sids(t, sysDir); !protected || len(names) != 2 {
			t.Errorf("after a pause the directory is open to %v", names)
		}
	}
}

func TestChildInstallRefusesALinkedParentWindows(t *testing.T) {
	m := newFleetMaster(t)
	root := realTemp(t)
	elsewhere, parent := filepath.Join(root, "elsewhere"), filepath.Join(root, "ProgramData", "tenant")
	for _, d := range []string{elsewhere, filepath.Dir(parent)} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", parent, elsewhere).CombinedOutput(); err != nil {
		t.Fatalf("mklink /J: %v %s", err, out)
	}
	sysDir := filepath.Join(parent, "child")
	prevDir, prevExe := childSystemDir, checkChildExe
	childSystemDir, checkChildExe = func() string { return sysDir }, func(string) error { return nil }
	t.Cleanup(func() { childSystemDir, checkChildExe = prevDir, prevExe })
	elevated(t, true)
	rec := &cmdRecorder{reply: func([]string) (string, error) { return "", nil }}
	rec.install(t)
	var out bytes.Buffer
	err := childInstall(context.Background(), strings.NewReader(m.code("server")), &out, sysDir, childInstallOpts{system: true, ceiling: "full", sandbox: "host"})
	if err == nil || !strings.Contains(err.Error(), "is a link") {
		t.Fatalf("install --system through a linked folder: %v\n%s", err, out.String())
	}
	if names, _ := os.ReadDir(elsewhere); len(names) != 0 {
		t.Errorf("the install wrote through the link: %v", names)
	}
	if names, protected := sids(t, elsewhere); protected {
		t.Errorf("the install sealed what the link points to: %v", names)
	}
	if len(rec.calls) != 0 {
		t.Errorf("the service manager was asked: %v", rec.calls)
	}
}

func TestASystemChildDoesNotStartOnAFolderItCannotClose(t *testing.T) {
	m := newFleetMaster(t)
	dir, digits, _ := enrollChild(t, m, "box", childInstallOpts{})
	mach := m.confirm("box", digits)
	link := filepath.Join(realTemp(t), "tenant")
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", link, filepath.Dir(dir)).CombinedOutput(); err != nil {
		t.Fatalf("mklink /J: %v %s", err, out)
	}
	sysDir := filepath.Join(link, filepath.Base(dir))
	prev := childSystemDir
	childSystemDir = func() string { return sysDir }
	t.Cleanup(func() { childSystemDir = prev })

	var logged bytes.Buffer
	for _, o := range []childRunOpts{{}, {trial: true}} {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		err := childRun(ctx, sysDir, slog.New(slog.NewTextHandler(&logged, nil)), o)
		cancel()
		if exitCode(err) != 2 || !strings.Contains(err.Error(), "does not start") || !strings.Contains(err.Error(), " is a link") ||
			!strings.Contains(err.Error(), "start the service again") {
			t.Fatalf("child run (%+v) on a folder that is a link: %v", o, err)
		}
	}
	if !strings.Contains(logged.String(), "level=ERROR") || !strings.Contains(logged.String(), " is a link") {
		t.Errorf("the child's log does not have the refusal as an error:\n%s", logged.String())
	}
	if _, err := fleet.ReadChildStatus(dir); err == nil {
		t.Error("the refused child recorded a link state: it got as far as its master")
	}
	if _, protected := sids(t, filepath.Dir(dir)); protected {
		t.Error("the refusal closed the folder the link points to")
	}
	said, err := status(sysDir)
	if exitCode(err) != 3 || !strings.Contains(said, "folder:   not safe to use") || !strings.Contains(said, " is a link") {
		t.Errorf("status on the linked folder: %v\n%s", err, said)
	}

	childSystemDir = prev
	if said, _ := status(dir); strings.Contains(said, "folder:") {
		t.Errorf("status of a child that is not the machine's own names a folder:\n%s", said)
	}
	startChild(t, dir)
	m.awaitOnline(mach.ID, true)
}

func TestCheckSystemParentOnlyLooks(t *testing.T) {
	parent := filepath.Join(realTemp(t), "tenant")
	sysDir := filepath.Join(parent, "child")
	if err := os.MkdirAll(sysDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := checkSystemParent(sysDir); err != nil {
		t.Fatalf("a folder this account made: %v", err)
	}
	if names, protected := sids(t, parent); protected {
		t.Errorf("the look closed the folder: %v", names)
	}
	link := filepath.Join(parent, "aside")
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", link, sysDir).CombinedOutput(); err != nil {
		t.Fatalf("mklink /J: %v %s", err, out)
	}
	var unsafe unsafeFolderError
	if err := checkSystemParent(sysDir); !errors.As(err, &unsafe) || unsafe.what != link+" is a link" {
		t.Errorf("a link beside the child's folder: %v", err)
	}
}

func TestChildExeSafeWindows(t *testing.T) {
	exe, _ := os.Executable()
	if err := childExeSafe(exe); err == nil || !strings.Contains(err.Error(), "runs this binary as SYSTEM") {
		t.Errorf("a binary under a user's profile: %v", err)
	}
	if err := childExeSafe(`C:\Program Files\Tenant\tenant.exe`); err != nil {
		t.Errorf("a binary under Program Files: %v", err)
	}
	if err := childExeSafe(`C:\Tenant\tenant.exe`); err == nil || !strings.Contains(err.Error(), "runs this binary as SYSTEM") {
		t.Errorf("a binary in a folder of its own on the system drive: %v", err)
	}
	m := newFleetMaster(t)
	sysDir := filepath.Join(t.TempDir(), "child")
	prev := childSystemDir
	childSystemDir = func() string { return sysDir }
	t.Cleanup(func() { childSystemDir = prev })
	elevated(t, true)
	code := m.code("box")
	var out bytes.Buffer
	err := childInstall(context.Background(), strings.NewReader(code), &out, sysDir, childInstallOpts{system: true, ceiling: "full", sandbox: "host"})
	if exitCode(err) != 2 || exists(sysDir) {
		t.Errorf("install --system from a user's folder: %v", err)
	}
	if _, digits, err := enrollWith(t, code, childInstallOpts{}); err != nil || digits == "" {
		t.Errorf("the code was spent by the refusal: %v", err)
	}
}

func TestChildCommandsOpenNoWindow(t *testing.T) {
	hwnd, _, _ := windows.NewLazySystemDLL("kernel32.dll").NewProc("GetConsoleWindow").Call()
	if hwnd != 0 {
		t.Skip("this test process has a console window, as a child under a service has not")
	}
	m, _, mach := upChild(t, childInstallOpts{})
	const probe = `'window=' + (Get-Process -Id $PID).MainWindowHandle`
	if res := m.ok(mach.ID, "os_exec", map[string]any{"command": probe, "timeout": 120}); !strings.Contains(res.Text, "window=0") {
		t.Errorf("a command a child ran has a console window: %q", res.Text)
	}
}
