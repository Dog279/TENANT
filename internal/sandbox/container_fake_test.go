package sandbox

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

const fakeDockerEnv = "TENANT_FAKE_DOCKER"

func fakeDockerMain() int {
	args := os.Args[1:]
	if logPath := os.Getenv("TENANT_FAKE_DOCKER_LOG"); logPath != "" {
		f, err := os.OpenFile(logPath, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
		if err == nil {
			var env []string
			for _, kv := range os.Environ() {
				up := strings.ToUpper(kv)
				if strings.HasPrefix(up, "DOCKER_") || strings.HasPrefix(up, "NVIDIA_") {
					env = append(env, kv)
				}
			}
			fmt.Fprintf(f, "%s\x1f%s\n", strings.Join(args, "\x1e"), strings.Join(env, "\x1e"))
			f.Close()
		}
	}
	if len(args) >= 2 && args[0] == "-H" {
		args = args[2:]
	}
	if len(args) >= 1 && args[0] == "--tlsverify" {
		args = args[1:]
	}
	for len(args) >= 2 && (args[0] == "--tlscacert" || args[0] == "--tlscert" || args[0] == "--tlskey") {
		args = args[2:]
	}
	if len(args) == 0 {
		return 2
	}
	if os.Getenv("TENANT_FAKE_DOCKER_DOWN") == "1" {
		fmt.Fprintln(os.Stderr, "Cannot connect to the Docker daemon. Is the docker daemon running?")
		return 1
	}
	switch args[0] {
	case "version":
		if os.Getenv("TENANT_FAKE_DOCKER_STALL") == "version" {
			time.Sleep(time.Minute)
			return 0
		}
		engine := firstNonEmptyStr(os.Getenv("TENANT_FAKE_DOCKER_ENGINE"), "29.8.0")
		fmt.Printf(`{"Client":{"Version":"29.8.0"},"Server":{"Version":%q,"Platform":{"Name":"Docker Desktop 4.92.0"},"Components":[{"Name":"runc","Version":"1.5.1"},{"Name":"containerd","Version":"2.1.5"}]}}`, engine)
		return 0
	case "info":
		switch {
		case os.Getenv("TENANT_FAKE_DOCKER_NOSECCOMP") == "1":
			fmt.Print(`{"SecurityOptions":["name=cgroupns"],"OSType":"linux","Driver":"overlay2"}`)
		case os.Getenv("TENANT_FAKE_DOCKER_ROOTLESS") == "1":
			fmt.Print(strings.Replace(probeBoxInfo, `"name=cgroupns"`, `"name=rootless", "name=cgroupns"`, 1))
		default:
			fmt.Print(probeBoxInfo)
		}
		return 0
	case "image":
		for _, a := range args {
			if a == "{{.Id}}" {
				fmt.Println(firstNonEmptyStr(os.Getenv("TENANT_FAKE_DOCKER_IMAGE_ID"), "sha256:1111"))
			}
		}
		return 0
	case "ps":
		if os.Getenv("TENANT_FAKE_DOCKER_STALL") == "ps" {
			time.Sleep(time.Minute)
			return 0
		}
		for _, entry := range strings.Split(os.Getenv("TENANT_FAKE_DOCKER_PS"), ",") {
			if f := strings.SplitN(entry, "=", 3); f[0] != "" {
				for len(f) < 2 {
					f = append(f, "")
				}
				fmt.Println(strings.Join(f, "\t"))
			}
		}
		return 0
	case "rm", "kill":
		return 0
	case "network":
		marker := os.Getenv("TENANT_FAKE_DOCKER_LOG") + ".net"
		_, statErr := os.Stat(marker)
		switch {
		case len(args) > 1 && args[1] == "create":
			if os.Getenv("TENANT_FAKE_DOCKER_NET") == "nocreate" {
				fmt.Fprintln(os.Stderr, "Error response from daemon: could not create")
				return 1
			}
			os.WriteFile(marker, nil, 0o600)
			fmt.Println("0123456789ab")
			return 0
		case len(args) > 1 && args[1] == "inspect":
			if os.Getenv("TENANT_FAKE_DOCKER_NET") == "open" {
				fmt.Println("true")
				return 0
			}
			if statErr != nil {
				fmt.Fprintln(os.Stderr, "Error response from daemon: network tenant-sbx not found")
				return 1
			}
			fmt.Println("false")
			return 0
		}
		return 2
	case "context":
		return 1
	case "run":
		if os.Getenv("TENANT_FAKE_DOCKER_STALL") == "run" {
			time.Sleep(time.Minute)
			return 0
		}
		runUser := ""
		if i := slices.Index(args, "--user"); i >= 0 && i+1 < len(args) {
			runUser = args[i+1]
		}
		if slices.Contains(args, mappedRootGuard) && os.Getenv("TENANT_FAKE_DOCKER_GUARD") == "refuse" {
			fmt.Fprintln(os.Stderr, mappedRootRefusal+" (uid 1000, gid 1001)")
			return mappedRootExit
		}
		for _, a := range args {
			if strings.HasPrefix(a, containerCheckCommand) {
				work := "work=writable"
				switch os.Getenv("TENANT_FAKE_DOCKER_WORK") {
				case "owner":
					if runUser == sandboxUser {
						work = "work=refused"
					}
				case "rootless":
					if runUser != "0:0" {
						work = "work=refused"
					}
				case "refused":
					work = "work=refused"
				}
				fmt.Println(work)
				fmt.Println(firstNonEmptyStr(os.Getenv("TENANT_FAKE_DOCKER_UIDMAP"), "         0          0 4294967295"))
				fmt.Println(firstNonEmptyStr(os.Getenv("TENANT_FAKE_DOCKER_KERNEL"), "6.18.54.1-microsoft-standard-WSL2"))
				if strings.Contains(a, idFilesPasswdMarker) {
					fmt.Println(idFilesPasswdMarker)
					fmt.Print(firstNonEmptyStr(os.Getenv("TENANT_FAKE_DOCKER_PASSWD"), fakeImagePasswd))
					fmt.Println(idFilesGroupMarker)
					fmt.Print(fakeImageGroup)
					fmt.Println(idFilesGIDMapMarker)
					fmt.Println(firstNonEmptyStr(os.Getenv("TENANT_FAKE_DOCKER_GIDMAP"), "         0          0 4294967295"))
				}
				return 0
			}
		}
		fmt.Println("fake-run")
		return 0
	}
	return 2
}

const (
	fakeImagePasswd = "root:x:0:0:root:/root:/bin/bash\n" +
		"games:x:1000:60:games:/usr/games:/usr/sbin/nologin\n" +
		"nobody:x:65534:65534:nobody:/nonexistent:/usr/sbin/nologin\n" +
		"sandbox:x:65532:65532::/home/sandbox:/bin/bash\n"
	fakeImageGroup = "root:x:0:\nusers:x:1001:\nnogroup:x:65534:\nsandbox:x:65532:\n"
)

func fakeDocker(t *testing.T) (*containerBackend, string) {
	t.Helper()
	oldIDDir, idDir := idFilesDir, t.TempDir()
	idFilesDir = func() (string, error) { return idDir, nil }
	t.Cleanup(func() { idFilesDir = oldIDDir })
	logPath := filepath.Join(t.TempDir(), "calls.log")
	t.Setenv(fakeDockerEnv, "1")
	t.Setenv("TENANT_FAKE_DOCKER_LOG", logPath)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	oldWSL, oldDesktop, oldPlain := probeWSL, desktopVersionProbe, plaintextDaemonAnswers
	probeWSL = func(context.Context) (string, string) { return "", "" }
	desktopVersionProbe = func() string { return "" }
	plaintextDaemonAnswers = func(context.Context) bool { return false }
	t.Cleanup(func() { probeWSL, desktopVersionProbe, plaintextDaemonAnswers = oldWSL, oldDesktop, oldPlain })
	b := Container(ContainerOptions{CLI: exe, Endpoint: "npipe:////./pipe/" + t.Name(), Instance: "inst-test"})
	return b, logPath
}

type fakeCall struct {
	argv []string
	env  []string
}

func readCalls(t *testing.T, logPath string) []fakeCall {
	t.Helper()
	data, err := os.ReadFile(logPath)
	if err != nil {
		return nil
	}
	var calls []fakeCall
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		if line == "" {
			continue
		}
		a, e, _ := strings.Cut(line, "\x1f")
		c := fakeCall{argv: strings.Split(a, "\x1e")}
		if e != "" {
			c.env = strings.Split(e, "\x1e")
		}
		calls = append(calls, c)
	}
	return calls
}

func TestFakeDocker_CleanLaunch(t *testing.T) {
	b, logPath := fakeDocker(t)
	t.Setenv("DOCKER_HOST", "tcp://evil.example:2375")
	t.Setenv("DOCKER_CONTEXT", "evil")
	t.Setenv("NVIDIA_VISIBLE_DEVICES", "all")
	if err := b.Available(context.Background()); err != nil {
		t.Fatalf("Available: %v", err)
	}
	calls := readCalls(t, logPath)
	if len(calls) == 0 {
		t.Fatal("the fake CLI was never called")
	}
	for _, c := range calls {
		if len(c.argv) < 2 || c.argv[0] != "-H" || c.argv[1] != "npipe:////./pipe/"+t.Name() {
			t.Errorf("call did not lead with the vetted endpoint: %v", c.argv)
		}
		if len(c.env) != 0 {
			t.Errorf("call %v inherited %v", c.argv[2:], c.env)
		}
	}
	var sub []string
	for _, c := range calls {
		sub = append(sub, c.argv[2])
	}
	if got := strings.Join(sub, ","); got != "version,info,image,run,kill" {
		t.Errorf("Available ran %q, want version,info,image,run,kill", got)
	}
}

func TestFakeDocker_ProbeCached(t *testing.T) {
	b, logPath := fakeDocker(t)
	ctx := context.Background()
	if err := b.Available(ctx); err != nil {
		t.Fatal(err)
	}
	if err := b.Available(ctx); err != nil {
		t.Fatal(err)
	}
	versions, runs := 0, 0
	for _, c := range readCalls(t, logPath) {
		switch c.argv[2] {
		case "version":
			versions++
		case "run":
			runs++
		}
	}
	if versions != 1 {
		t.Fatalf("docker version was run %d times across two Available calls, want 1 (cached)", versions)
	}
	if runs != 1 {
		t.Fatalf("the container check ran %d times across two Available calls, want 1 (cached)", runs)
	}
}

func TestFakeDocker_ContainerCheck(t *testing.T) {
	b, logPath := fakeDocker(t)
	ctx := context.Background()
	if d := b.Probe(ctx).Detail; !strings.Contains(d, "Container check: not run yet") {
		t.Fatalf("Probe before first use should say the check has not run: %s", d)
	}
	for _, c := range readCalls(t, logPath) {
		if c.argv[2] == "run" {
			t.Fatal("Probe ran a container")
		}
	}
	if err := b.Available(ctx); err != nil {
		t.Fatalf("Available: %v", err)
	}
	if d := b.Probe(ctx).Detail; !strings.Contains(d, "container check: userns off (no ECI), kernel 6.18.54.1-microsoft-standard-WSL2") {
		t.Fatalf("Probe after the check should report it: %s", d)
	}
	var run []string
	for _, c := range readCalls(t, logPath) {
		if c.argv[2] == "run" {
			run = c.argv[2:]
		}
	}
	joined := strings.Join(run, " ")
	for _, want := range []string{"--network none", "--read-only", "--cap-drop ALL", "--pull never"} {
		if !strings.Contains(joined, want) {
			t.Errorf("the check container's argv lacks %q: %s", want, joined)
		}
	}
}

func TestFakeDocker_RunReportsItsConfinement(t *testing.T) {
	b, _ := fakeDocker(t)
	ctx := context.Background()
	t.Setenv("TENANT_FAKE_DOCKER_IMAGE_ID", "sha256:abcd")
	if err := b.Available(ctx); err != nil {
		t.Fatalf("Available: %v", err)
	}
	work, src := t.TempDir(), t.TempDir()
	res, err := b.Run(ctx, Command{Shell: "echo hi"}, Policy{
		WorkDir: work, ReadRoots: []string{src}, Network: NetNone, Enforce: true,
		Limits: Limits{Wall: 30 * time.Second, MaxOutputBytes: 4096, MaxPIDs: 32},
		Env:    EnvPolicy{Pass: []string{"LANG", "PATH", "CI"}},
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	c := res.Confinement
	if c == nil {
		t.Fatal("a container run reported no confinement")
	}
	if c.Image != b.image || c.ImageID != "sha256:abcd" || c.Network != "none" {
		t.Errorf("image %q id %q network %q", c.Image, c.ImageID, c.Network)
	}
	if strings.Join(c.Env, " ") != "LANG CI" {
		t.Errorf("env names = %q, want LANG and CI", c.Env)
	}
	want := 2
	if r, err := filepath.EvalSymlinks(work); err == nil && r != work && runtime.GOOS != "windows" {
		want = 4
	}
	if len(c.Mounts) != want || !strings.HasSuffix(c.Mounts[0], "(rw)") || !strings.HasSuffix(c.Mounts[1], "(ro)") ||
		!strings.Contains(c.Mounts[0], " -> ") {
		t.Fatalf("mounts = %q, want %d: the work dir read-write then the read root read-only", c.Mounts, want)
	}
	if want == 4 && (!strings.HasSuffix(c.Mounts[2], " -> "+work+" (rw)") || !strings.HasSuffix(c.Mounts[3], " -> "+src+" (ro)")) {
		t.Errorf("mounts = %q, want each folder again at the name it was given", c.Mounts)
	}
	for _, want := range []string{"pids=32", "memory=", "cpus=", "wall=30s", "output=4096B"} {
		if !strings.Contains(c.Limits, want) {
			t.Errorf("limits %q lack %q", c.Limits, want)
		}
	}
	if c.OutputBytes != int64(len("fake-run\n")) || c.Capped || c.Elapsed <= 0 {
		t.Errorf("output %d bytes, capped %v, elapsed %s", c.OutputBytes, c.Capped, c.Elapsed)
	}
}

func TestFakeDocker_ContainerCheckSeesUserNamespace(t *testing.T) {
	b, _ := fakeDocker(t)
	t.Setenv("TENANT_FAKE_DOCKER_UIDMAP", "         0     100000      65536")
	if err := b.Available(context.Background()); err != nil {
		t.Fatalf("Available: %v", err)
	}
	if d := b.Probe(context.Background()).Detail; !strings.Contains(d, "container check: userns on") {
		t.Fatalf("a remapped uid 0 should read as a user namespace: %s", d)
	}
}

func runUsers(t *testing.T, logPath string) []string {
	t.Helper()
	var users []string
	for _, c := range readCalls(t, logPath) {
		if len(c.argv) < 3 || c.argv[2] != "run" {
			continue
		}
		user := "<none>"
		if i := slices.Index(c.argv, "--user"); i >= 0 && i+1 < len(c.argv) {
			user = c.argv[i+1]
		}
		users = append(users, user)
	}
	return users
}

func asAccount(t *testing.T, user string) {
	t.Helper()
	old := ownRunUser
	ownRunUser = func() string { return user }
	t.Cleanup(func() { ownRunUser = old })
}

func TestFakeDocker_RunsAsTenantsOwnUserWhereTheImagesUserCannotWrite(t *testing.T) {
	b, logPath := fakeDocker(t)
	t.Setenv("TENANT_FAKE_DOCKER_WORK", "owner")
	asAccount(t, "1000:1001")
	ctx := context.Background()
	if err := b.Available(ctx); err != nil {
		t.Fatalf("Available: %v", err)
	}
	if got := strings.Join(runUsers(t, logPath), " "); got != sandboxUser+" 1000:1001" {
		t.Fatalf("the check ran as %q, want the image's user and then Tenant's own", got)
	}
	if got := b.runUser(); got != "1000:1001" {
		t.Fatalf("runUser = %q, want Tenant's own", got)
	}
	res, err := b.Run(ctx, Command{Shell: "echo hi"}, Policy{WorkDir: t.TempDir(), Network: NetNone, Enforce: true})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.Confinement == nil || res.Confinement.User != "1000:1001" {
		t.Errorf("the run's record says user %+v, want 1000:1001", res.Confinement)
	}
	calls := readCalls(t, logPath)
	var last []string
	for _, c := range calls {
		if c.argv[2] == "run" {
			last = c.argv
		}
	}
	joined := strings.Join(last, "\x00")
	for _, want := range []string{"--user\x001000:1001\x00--cap-drop\x00ALL\x00--security-opt\x00no-new-privileges", ",mode=0700,uid=1000,gid=1001"} {
		if !strings.Contains(joined, want) {
			t.Errorf("the command's argv lacks %q: %q", want, last)
		}
	}
	if strings.Contains(joined, "65532") {
		t.Errorf("the command's argv still names the image's user: %q", last)
	}
	for ctr, wantLine := range map[string]string{
		passwdInContainer: "sandbox:x:1000:1001::/home/sandbox:/bin/bash\n",
		groupInContainer:  "sandbox:x:1001:\n",
	} {
		var src string
		for i, a := range last {
			if a == "--mount" && i+1 < len(last) && strings.Contains(last[i+1], ",dst="+ctr+",") {
				if !strings.HasSuffix(last[i+1], ",readonly") {
					t.Errorf("%s is mounted writable: %q", ctr, last[i+1])
				}
				src, _, _ = strings.Cut(strings.TrimPrefix(last[i+1], "type=bind,src="), ",dst=")
			}
		}
		got, err := os.ReadFile(src)
		if err != nil || !strings.Contains(string(got), wantLine) {
			t.Errorf("the command's %s is %q (%q, %v), want a file with the line %q", ctr, src, got, err, wantLine)
		}
		if strings.Contains(string(got), "games") || strings.Contains(string(got), "users:") {
			t.Errorf("the command's %s gives its user id a second name: %q", ctr, got)
		}
		onRecord := false
		for _, m := range res.Confinement.Mounts {
			onRecord = onRecord || strings.Contains(m, ctr)
		}
		if !onRecord {
			t.Errorf("the run's record does not list %s: %q", ctr, res.Confinement.Mounts)
		}
	}
	if got := b.settledRunUser(ctx); got != "1000:1001" {
		t.Errorf("settledRunUser = %q, want Tenant's own for every kind of run", got)
	}
	if d := b.Probe(ctx).Detail; !strings.Contains(d, "commands run as uid:gid 1000:1001") {
		t.Errorf("the probe does not say who commands run as: %s", d)
	}
}

func TestFakeDocker_KeepsTheImagesUserWhereItCanWrite(t *testing.T) {
	b, logPath := fakeDocker(t)
	asAccount(t, "1000:1001")
	ctx := context.Background()
	if err := b.Available(ctx); err != nil {
		t.Fatalf("Available: %v", err)
	}
	res, err := b.Run(ctx, Command{Shell: "echo hi"}, Policy{WorkDir: t.TempDir(), Network: NetNone, Enforce: true})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := strings.Join(runUsers(t, logPath), " "); got != sandboxUser+" "+sandboxUser {
		t.Fatalf("runs were as %q, want one check and one command, both as the image's user", got)
	}
	if res.Confinement == nil || res.Confinement.User != sandboxUser {
		t.Errorf("the run's record says user %+v, want %s", res.Confinement, sandboxUser)
	}
	for _, c := range readCalls(t, logPath) {
		if j := strings.Join(c.argv, " "); strings.Contains(j, "dst=/etc/") || strings.Contains(j, idFilesPasswdMarker) {
			t.Errorf("the image's user was given id files, or asked for them: %q", c.argv)
		}
	}
	if d := b.Probe(ctx).Detail; strings.Contains(d, "commands run as") {
		t.Errorf("the probe names a run user where the image's is kept: %s", d)
	}
}

func TestFakeDocker_NeverRunsACommandAsRoot(t *testing.T) {
	b, logPath := fakeDocker(t)
	t.Setenv("TENANT_FAKE_DOCKER_WORK", "owner")
	asAccount(t, "")
	ctx := context.Background()
	if err := b.Available(ctx); err != nil {
		t.Fatalf("Available: %v", err)
	}
	if _, err := b.Run(ctx, Command{Shell: "echo hi"}, Policy{WorkDir: t.TempDir(), Network: NetNone, Enforce: true}); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := strings.Join(runUsers(t, logPath), " "); got != sandboxUser+" "+sandboxUser {
		t.Fatalf("runs were as %q, want the image's user throughout", got)
	}
	if d := b.Probe(ctx).Detail; !strings.Contains(d, "no user of its own") {
		t.Errorf("the probe does not say why the image's user is kept: %s", d)
	}
}

func TestFakeDocker_KeepsTheImagesUserWhereNeitherCanWrite(t *testing.T) {
	b, logPath := fakeDocker(t)
	t.Setenv("TENANT_FAKE_DOCKER_WORK", "refused")
	asAccount(t, "1000:1001")
	ctx := context.Background()
	if err := b.Available(ctx); err != nil {
		t.Fatalf("Available: %v", err)
	}
	if _, err := b.Run(ctx, Command{Shell: "echo hi"}, Policy{WorkDir: t.TempDir(), Network: NetNone, Enforce: true}); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := strings.Join(runUsers(t, logPath), " "); got != sandboxUser+" 1000:1001 "+sandboxUser {
		t.Fatalf("runs were as %q, want both users tried and the image's kept", got)
	}
	if d := b.Probe(ctx).Detail; !strings.Contains(d, "neither the image's user") {
		t.Errorf("the probe does not say that neither user can write: %s", d)
	}
}

func rootlessEngine(t *testing.T) {
	t.Helper()
	t.Setenv("TENANT_FAKE_DOCKER_ROOTLESS", "1")
	t.Setenv("TENANT_FAKE_DOCKER_WORK", "rootless")
	t.Setenv("TENANT_FAKE_DOCKER_UIDMAP", "         0       1000          1\n         1     165536      65536")
	t.Setenv("TENANT_FAKE_DOCKER_GIDMAP", "         0       1001          1\n         1     165536      65536")
}

func lastRun(t *testing.T, logPath string) []string {
	t.Helper()
	var last []string
	for _, c := range readCalls(t, logPath) {
		if len(c.argv) > 2 && c.argv[2] == "run" {
			last = c.argv
		}
	}
	return last
}

func TestFakeDocker_RootlessEngineRunsAsItsMappedRoot(t *testing.T) {
	b, logPath := fakeDocker(t)
	rootlessEngine(t)
	asAccount(t, "1000:1001")
	ctx := context.Background()
	if err := b.Available(ctx); err != nil {
		t.Fatalf("Available: %v", err)
	}
	if got := strings.Join(runUsers(t, logPath), " "); got != sandboxUser+" 1000:1001 0:0" {
		t.Fatalf("the check ran as %q, want the image's user, Tenant's own and then the mapped uid 0", got)
	}
	guard := "\x00sh\x00-c\x00" + mappedRootGuard + "\x00tenant-mapped-root\x001000\x001001\x00"
	if check := strings.Join(lastRun(t, logPath), "\x00"); !strings.Contains(check, guard) {
		t.Fatalf("the check as uid 0 did not start in the guard: %q", lastRun(t, logPath))
	}
	res, err := b.Run(ctx, Command{Shell: "echo hi"}, Policy{WorkDir: t.TempDir(), Network: NetNone, Enforce: true})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if c := res.Confinement; c == nil || c.User != "0:0" || c.HostUser != "1000:1001" {
		t.Errorf("the run's record says %+v, want uid 0 and the account it is on the machine", res.Confinement)
	}
	last := lastRun(t, logPath)
	joined := strings.Join(last, "\x00")
	for _, want := range []string{
		"--user\x000:0\x00--cap-drop\x00ALL\x00--security-opt\x00no-new-privileges",
		",mode=0700,uid=0,gid=0",
		guard + "sh\x00-c\x00echo hi",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("the command's argv lacks %q: %q", want, last)
		}
	}
	named := false
	for i, a := range last {
		if a == "--mount" && strings.Contains(last[i+1], ",dst="+passwdInContainer+",") {
			src, _, _ := strings.Cut(strings.TrimPrefix(last[i+1], "type=bind,src="), ",dst=")
			got, err := os.ReadFile(src)
			named = err == nil && strings.Contains(string(got), "sandbox:x:0:0::/home/sandbox:/bin/bash\n") && !strings.Contains(string(got), "root:")
		}
	}
	if !named {
		t.Errorf("uid 0 is not named sandbox by a passwd of the run's: %q", last)
	}
	if d := b.Probe(ctx).Detail; !strings.Contains(d, "commands run as uid:gid 0:0 inside the container") || !strings.Contains(d, "1000:1001 on this machine") || !strings.Contains(d, "never root on the machine") {
		t.Errorf("the probe does not say who commands run as: %s", d)
	}
	refused := Result{Violations: []Violation{{Kind: "network", Detail: "refused"}}}
	d, err := b.GrantedRunHash(ctx, Command{Shell: "curl example.com"}, Policy{Network: NetNone, Enforce: true}, refused)
	if err != nil || d == EscalationHash("sh", []string{"curl example.com"}, []string{"work\x00<scratch>"}, sandboxNetwork, "sha256:1111") {
		t.Errorf("a run as the mapped uid 0 has the digest of one as the image's user (%q, %v)", d, err)
	}
}

func TestFakeDocker_NoMappedRootWithoutTheWholeEvidence(t *testing.T) {
	for name, tc := range map[string]struct {
		account string
		setup   func(*testing.T)
		note    string
	}{
		"the engine does not say it is rootless": {"1000:1001", func(t *testing.T) { t.Setenv("TENANT_FAKE_DOCKER_ROOTLESS", "") }, "a remapped engine"},
		"uid 0 is another account":               {"1002:1001", nil, "do not map uid 0 to this account alone"},
		"gid 0 is another group":                 {"1000:1000", nil, "do not map uid 0 to this account alone"},
		"uid 0 is the account and more": {"1000:1001", func(t *testing.T) {
			t.Setenv("TENANT_FAKE_DOCKER_UIDMAP", "         0       1000      65536")
		}, "do not map uid 0 to this account alone"},
		"uid 0 is root on the machine": {"1000:1001", func(t *testing.T) {
			t.Setenv("TENANT_FAKE_DOCKER_UIDMAP", "         0          0 4294967295")
		}, "do not map uid 0 to this account alone"},
		"Tenant is root": {"", nil, "no user of its own"},
	} {
		t.Run(name, func(t *testing.T) {
			b, logPath := fakeDocker(t)
			rootlessEngine(t)
			if tc.setup != nil {
				tc.setup(t)
			}
			asAccount(t, tc.account)
			ctx := context.Background()
			if err := b.Available(ctx); err != nil {
				t.Fatalf("Available: %v", err)
			}
			if _, err := b.Run(ctx, Command{Shell: "echo hi"}, Policy{WorkDir: t.TempDir(), Network: NetNone, Enforce: true}); err != nil {
				t.Fatalf("Run: %v", err)
			}
			for _, c := range readCalls(t, logPath) {
				if j := strings.Join(c.argv, "\x00"); strings.Contains(j, "--user\x000:") || strings.Contains(j, ":0\x00--cap-drop") || strings.Contains(j, "tenant-mapped-root") {
					t.Fatalf("a container was started as uid 0 or gid 0: %q", c.argv)
				}
			}
			if got := lastRun(t, logPath); !strings.Contains(strings.Join(got, "\x00"), "--user\x00"+sandboxUser+"\x00") {
				t.Errorf("the command did not run as the image's user: %q", got)
			}
			if d := b.Probe(ctx).Detail; !strings.Contains(d, tc.note) {
				t.Errorf("the probe does not say why (%q): %s", tc.note, d)
			}
		})
	}
	b, logPath := fakeDocker(t)
	rootlessEngine(t)
	t.Setenv("TENANT_FAKE_DOCKER_WORK", "refused")
	asAccount(t, "1000:1001")
	if err := b.Available(context.Background()); err != nil {
		t.Fatalf("Available: %v", err)
	}
	if _, err := b.Run(context.Background(), Command{Shell: "echo hi"}, Policy{WorkDir: t.TempDir(), Network: NetNone, Enforce: true}); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := strings.Join(runUsers(t, logPath), " "); got != sandboxUser+" 1000:1001 0:0 "+sandboxUser {
		t.Errorf("runs were as %q, want uid 0 tried once and the image's user kept", got)
	}
}

func TestFakeDocker_TheGuardStopsAMappedRootThatIsNoLongerOne(t *testing.T) {
	b, logPath := fakeDocker(t)
	rootlessEngine(t)
	asAccount(t, "1000:1001")
	ctx := context.Background()
	if err := b.Available(ctx); err != nil {
		t.Fatalf("Available: %v", err)
	}
	t.Setenv("TENANT_FAKE_DOCKER_GUARD", "refuse")
	res, err := b.Run(ctx, Command{Shell: "echo hi"}, Policy{WorkDir: t.TempDir(), Network: NetNone, Enforce: true})
	if err == nil || !strings.Contains(err.Error(), "no longer the account that runs Tenant") {
		t.Fatalf("Run = %+v, %v; want the guard's refusal as an error", res, err)
	}
	if strings.Contains(res.Output, "fake-run") {
		t.Errorf("the command ran: %q", res.Output)
	}
	if b.cache.lastCheck() != nil {
		t.Error("the check that said uid 0 was the account is still trusted")
	}
	if _, err := b.Run(ctx, Command{Shell: "echo hi"}, Policy{WorkDir: t.TempDir(), Network: NetNone, Enforce: true}); err != nil {
		t.Fatalf("the run after: %v", err)
	}
	if got := lastRun(t, logPath); !strings.Contains(strings.Join(got, "\x00"), "--user\x00"+sandboxUser+"\x00") {
		t.Errorf("the run after the refusal was not as the image's user: %q", got)
	}
}

func TestFakeDocker_ApprovalDigestCoversTheRunUser(t *testing.T) {
	refused := Result{Violations: []Violation{{Kind: "network", Detail: "refused"}}}
	asAccount(t, "1000:1001")
	digests := map[string]string{}
	for _, engine := range []string{"shares", "shares again", "owner"} {
		t.Run(engine, func(t *testing.T) {
			b, _ := fakeDocker(t)
			if engine == "owner" {
				t.Setenv("TENANT_FAKE_DOCKER_WORK", "owner")
			}
			ctx := context.Background()
			if err := b.Available(ctx); err != nil {
				t.Fatalf("Available: %v", err)
			}
			d, err := b.GrantedRunHash(ctx, Command{Shell: "curl example.com"}, Policy{Network: NetNone, Enforce: true}, refused)
			if err != nil {
				t.Fatalf("GrantedRunHash: %v", err)
			}
			digests[engine] = d
		})
	}
	images := digests["shares"]
	if images == "" || digests["shares again"] != images {
		t.Fatalf("the same run has two digests: %q and %q", images, digests["shares again"])
	}
	if digests["owner"] == "" || digests["owner"] == images {
		t.Fatalf("a run as Tenant's own user has the digest of one as the image's user (%q)", digests["owner"])
	}
	if want := EscalationHash("sh", []string{"curl example.com"}, []string{"work\x00<scratch>"}, sandboxNetwork, "sha256:1111"); images != want {
		t.Fatalf("the image's user changed the digest: %s, want %s", images, want)
	}
}

func TestFakeDocker_EngineThatCannotStartAContainer(t *testing.T) {
	b, logPath := fakeDocker(t)
	t.Setenv("TENANT_FAKE_DOCKER_STALL", "run")
	old := containerCheckTimeout
	containerCheckTimeout = 400 * time.Millisecond
	t.Cleanup(func() { containerCheckTimeout = old })
	ctx := context.Background()
	frozen := time.Now()
	b.cache.now = func() time.Time { return frozen }
	start := time.Now()
	err := b.Available(ctx)
	if took := time.Since(start); took > 60*time.Second {
		t.Fatalf("Available took %s against an engine that cannot start a container", took)
	}
	if err == nil || !strings.Contains(err.Error(), "did not start and finish a container") {
		t.Fatalf("Available = %v, want the reason the engine is unusable", err)
	}
	again := b.Available(ctx)
	if again == nil || again.Error() != err.Error() {
		t.Fatalf("second Available = %v, want the cached refusal", again)
	}
	runs := 0
	for _, c := range readCalls(t, logPath) {
		if c.argv[2] == "run" {
			runs++
		}
	}
	if runs != 1 {
		t.Fatalf("the check ran %d times inside its back-off, want 1", runs)
	}
}

func TestParseContainerCheck(t *testing.T) {
	cases := []struct {
		name, out  string
		userns     bool
		kernel     string
		wantErrHas string
	}{
		{"no namespace", "         0          0 4294967295\n6.18.54.1-microsoft-standard-WSL2\n", false, "6.18.54.1-microsoft-standard-WSL2", ""},
		{"remapped", "0 100000 65536\n6.19.2\n", true, "6.19.2", ""},
		{"two rows", "0 1000 1\n1 100000 65535\n6.19.2\n", true, "6.19.2", ""},
		{"windows line ends", "0 0 4294967295\r\n6.19.2\r\n", false, "6.19.2", ""},
		{"work writable", "work=writable\n0 0 4294967295\n6.19.2\n", false, "6.19.2", ""},
		{"work refused", "work=refused\n0 0 4294967295\n6.19.2\n", false, "6.19.2", ""},
		{"work refused, remapped", "work=refused\r\n0 100000 65536\r\n6.19.2\r\n", true, "6.19.2", ""},
		{"a work line and a kernel", "work=refused\n6.19.2\n", false, "", "not a uid map and a kernel"},
		{"kernel only", "6.19.2\n", false, "", "not a uid map and a kernel"},
		{"empty", "", false, "", "not a uid map and a kernel"},
		{"not a map", "permission denied\n6.19.2\n", false, "", "not three numbers"},
	}
	for _, c := range cases {
		got, err := parseContainerCheck(c.out)
		if c.wantErrHas != "" {
			if err == nil || !strings.Contains(err.Error(), c.wantErrHas) {
				t.Errorf("%s: err = %v, want one containing %q", c.name, err, c.wantErrHas)
			}
			continue
		}
		if err != nil || got.userns != c.userns || got.kernel != c.kernel {
			t.Errorf("%s: got %+v, %v; want userns=%v kernel=%q", c.name, got, err, c.userns, c.kernel)
			continue
		}
		if want := strings.HasPrefix(c.name, "work refused"); got.workRefused != want {
			t.Errorf("%s: workRefused = %v, want %v", c.name, got.workRefused, want)
		}
	}
}

func TestCheckRunningKernel(t *testing.T) {
	cases := []struct {
		name, installed, running string
		refuse, warn             string
	}{
		{"both current", "6.18.58.1-1", "6.18.58.1-microsoft-standard-WSL2", "", ""},
		{"running trails installed, above the floor", "6.18.58.1-1", "6.18.54.1-microsoft-standard-WSL2", "", "still running 6.18.54.1-microsoft-standard-WSL2"},
		{"running below the floor, installed above it", "6.18.58.1-1", "6.18.30.2-microsoft-standard-WSL2", "predates the CVE-2026-53362 fix", ""},
		{"no kernel reported", "6.18.58.1-1", "", "", "reported no kernel version"},
		{"unparseable", "6.18.58.1-1", "custom", "", "could not be parsed"},
		{"no installed line", "", "6.18.54.1-microsoft-standard-WSL2", "", ""},
	}
	for _, c := range cases {
		g := checkRunningKernel(c.installed, c.running)
		refuse, warn := strings.Join(g.refuse, "; "), strings.Join(g.warn, "; ")
		if (c.refuse == "") != (refuse == "") || !strings.Contains(refuse, c.refuse) {
			t.Errorf("%s: refuse = %q, want one containing %q", c.name, refuse, c.refuse)
		}
		if (c.warn == "") != (warn == "") || !strings.Contains(warn, c.warn) {
			t.Errorf("%s: warn = %q, want one containing %q", c.name, warn, c.warn)
		}
	}
}

func TestFakeDocker_RefusesBelowFloor(t *testing.T) {
	b, _ := fakeDocker(t)
	t.Setenv("TENANT_FAKE_DOCKER_ENGINE", "28.3.0")
	err := b.Available(context.Background())
	if err == nil || !strings.Contains(err.Error(), "engine 28.3.0 is below the floor") {
		t.Fatalf("expected the engine floor refusal, got %v", err)
	}
	if caps := b.Probe(context.Background()); caps.Filesystem == EnforceFull || !strings.Contains(caps.Detail, "floor") {
		t.Fatalf("Probe must not claim enforcement below the floor: %+v", caps)
	}
}

func TestFakeDocker_RefusesWithoutSeccomp(t *testing.T) {
	b, _ := fakeDocker(t)
	t.Setenv("TENANT_FAKE_DOCKER_NOSECCOMP", "1")
	err := b.Available(context.Background())
	if err == nil || !strings.Contains(err.Error(), "seccomp") {
		t.Fatalf("expected the seccomp refusal, got %v", err)
	}
}

func TestFakeDocker_RefusesPlaintextDaemon(t *testing.T) {
	b, logPath := fakeDocker(t)
	plaintextDaemonAnswers = func(context.Context) bool { return true }
	err := b.Available(context.Background())
	if err == nil || !strings.Contains(err.Error(), plaintextDaemonAddr) {
		t.Fatalf("expected the 2375 refusal, got %v", err)
	}
	if calls := readCalls(t, logPath); len(calls) != 0 {
		t.Fatalf("the CLI must not be called while 2375 answers, got %d calls", len(calls))
	}
}

func TestFakeDocker_RefusesBadEndpoint(t *testing.T) {
	b, _ := fakeDocker(t)
	b.explicitEP = "tcp://10.0.0.9:2375"
	err := b.Available(context.Background())
	if err == nil || !strings.Contains(err.Error(), "without TLS") {
		t.Fatalf("expected the tcp refusal, got %v", err)
	}
}

func TestFakeDocker_GrantedRunHash(t *testing.T) {
	b, _ := fakeDocker(t)
	ctx := context.Background()
	dirA, dirB := t.TempDir(), t.TempDir()
	refusedAt := func(dir string) Result {
		return Result{ExitCode: 1, Violations: []Violation{{Kind: "filesystem", Detail: "read-only", Path: dir}}}
	}
	hash := func(cmd string, pol Policy, refused Result) string {
		t.Helper()
		h, err := b.GrantedRunHash(ctx, Command{Shell: cmd}, pol, refused)
		if err != nil || h == "" {
			t.Fatalf("GrantedRunHash: %q, %v", h, err)
		}
		return h
	}
	pol := Policy{Network: NetNone, Enforce: true}
	base := hash("touch x", pol, refusedAt(dirA))
	if again := hash("touch x", pol, refusedAt(dirA)); again != base {
		t.Fatal("the same run hashed differently twice (a scratch work dir must not count)")
	}
	if hash("touch y", pol, refusedAt(dirA)) == base {
		t.Error("another command has the same digest")
	}
	if hash("touch x", pol, refusedAt(dirB)) == base {
		t.Error("another granted folder has the same digest")
	}
	if hash("touch x", pol, Result{ExitCode: 1, Violations: []Violation{{Kind: "network", Detail: "no route"}}}) == base {
		t.Error("a network grant has the same digest as a folder grant")
	}
	t.Setenv("TENANT_FAKE_DOCKER_IMAGE_ID", "sha256:2222")
	if hash("touch x", pol, refusedAt(dirA)) == base {
		t.Error("the image tag now points at another image and the digest did not move")
	}
	if _, err := b.GrantedRunHash(ctx, Command{Shell: "touch x"}, pol, Result{ExitCode: 1, Violations: []Violation{{Kind: "limit", Detail: "oom"}}}); err == nil {
		t.Error("a refusal with nothing to grant must have no digest")
	}
}

func TestFakeDocker_TCPEndpointIsAlwaysLaunchedWithTLS(t *testing.T) {
	_, logPath := fakeDocker(t)
	exe, _ := os.Executable()
	certs := t.TempDir()
	ctx := context.Background()

	bare := Container(ContainerOptions{CLI: exe, Endpoint: "tcp://10.0.0.9:2376", TLSCertDir: certs, Instance: "inst-test"})
	err := bare.Available(ctx)
	if err == nil || !strings.Contains(err.Error(), "needs mutual TLS") || !strings.Contains(err.Error(), "ca.pem") {
		t.Fatalf("a tcp:// endpoint with no certificate files must be refused, got %v", err)
	}
	if calls := readCalls(t, logPath); len(calls) != 0 {
		t.Fatalf("the CLI was called for a tcp:// endpoint that has no TLS material: %v", calls[0].argv)
	}

	for _, f := range []string{"ca.pem", "cert.pem", "key.pem"} {
		if err := os.WriteFile(filepath.Join(certs, f), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	b := Container(ContainerOptions{CLI: exe, Endpoint: "tcp://10.0.0.10:2376", TLSCertDir: certs, Instance: "inst-test"})
	if err := b.Available(ctx); err != nil {
		t.Fatalf("Available with TLS material: %v", err)
	}
	calls := readCalls(t, logPath)
	if len(calls) == 0 {
		t.Fatal("the fake CLI was never called")
	}
	want := []string{"-H", "tcp://10.0.0.10:2376", "--tlsverify",
		"--tlscacert", filepath.Join(certs, "ca.pem"), "--tlscert", filepath.Join(certs, "cert.pem"), "--tlskey", filepath.Join(certs, "key.pem")}
	for _, c := range calls {
		if len(c.argv) <= len(want) || strings.Join(c.argv[:len(want)], "|") != strings.Join(want, "|") {
			t.Errorf("a call to a tcp:// endpoint did not lead with the endpoint and its TLS flags: %v", c.argv)
		}
	}
}

func TestTLSArgs_OnlyForTCP(t *testing.T) {
	b := Container(ContainerOptions{TLSCertDir: t.TempDir()})
	for _, ep := range []string{"npipe:////./pipe/dockerDesktopLinuxEngine", "unix:///var/run/docker.sock", "ssh://ops@build-host"} {
		if args, err := b.tlsArgs(ep); err != nil || len(args) != 0 {
			t.Errorf("tlsArgs(%q) = %v, %v; want nothing", ep, args, err)
		}
	}
}

func TestFakeDocker_SweepLeftovers(t *testing.T) {
	b, logPath := fakeDocker(t)
	t.Setenv("TENANT_FAKE_DOCKER_PS", "aaa111=inst-test,zzz999=inst-other=run-old,bbb222=inst-test=run-old,ccc333,ddd444=inst-test-2,eee555=inst-test="+b.run)
	n, err := b.SweepLeftovers(context.Background())
	if err != nil || n != 2 {
		t.Fatalf("SweepLeftovers = (%d, %v), want (2, nil)", n, err)
	}
	var seen []string
	for _, c := range readCalls(t, logPath) {
		seen = append(seen, strings.Join(c.argv[2:], " "))
	}
	want := []string{
		"ps -a --no-trunc --format {{.ID}}\t{{.Label \"" + labelInstance + "\"}}\t{{.Label \"" + labelRun + "\"}}",
		"rm -f aaa111",
		"rm -f bbb222",
	}
	if strings.Join(seen, "|") != strings.Join(want, "|") {
		t.Fatalf("sweep ran %q, want %q", seen, want)
	}
	if b.run == "" || b.run != Container(ContainerOptions{}).run {
		t.Fatalf("the run label is %q on one backend and %q on another: one process, one value, never empty", b.run, Container(ContainerOptions{}).run)
	}
}

func TestFakeDocker_RunCarriesTheRunLabel(t *testing.T) {
	b, logPath := fakeDocker(t)
	ctx := context.Background()
	if err := b.Available(ctx); err != nil {
		t.Fatalf("Available: %v", err)
	}
	if _, err := b.Run(ctx, Command{Shell: "echo hi"}, Policy{WorkDir: t.TempDir(), Network: NetNone, Enforce: true,
		Limits: Limits{Wall: 30 * time.Second, MaxOutputBytes: 4096}}); err != nil {
		t.Fatalf("Run: %v", err)
	}
	calls, runs := readCalls(t, logPath), 0
	for _, c := range calls {
		if len(c.argv) < 3 || c.argv[2] != "run" {
			continue
		}
		runs++
		argv := "\x00" + strings.Join(c.argv, "\x00") + "\x00"
		for _, label := range []string{labelInstance + "=" + b.instance, labelRun + "=" + b.run} {
			if !strings.Contains(argv, "\x00--label\x00"+label+"\x00") {
				t.Errorf("a run without the label %s: %q", label, c.argv)
			}
		}
	}
	if runs == 0 {
		t.Fatalf("the fake CLI ran no container: %v", calls)
	}
}

func TestStopAllContainers(t *testing.T) {
	b, logPath := fakeDocker(t)
	SetContainerDefaults(ContainerOptions{CLI: b.cli, Endpoint: b.explicitEP, Instance: b.instance})
	t.Cleanup(func() { SetContainerDefaults(ContainerOptions{}) })
	t.Setenv("TENANT_FAKE_DOCKER_PS", "aaa111=1,redis999,bbb222=1,ccc333=0")
	found, failed, err := StopAllContainers(context.Background())
	if err != nil || found != 2 || failed != 0 {
		t.Fatalf("StopAllContainers = (%d, %d, %v), want (2, 0, nil)", found, failed, err)
	}
	var seen []string
	for _, c := range readCalls(t, logPath) {
		seen = append(seen, strings.Join(c.argv[2:], " "))
	}
	want := []string{
		"ps -a --no-trunc --format {{.ID}}\t{{.Label \"" + labelSandbox + "\"}}",
		"rm -f aaa111",
		"rm -f bbb222",
	}
	if strings.Join(seen, "|") != strings.Join(want, "|") {
		t.Fatalf("stop-all ran %q, want %q", seen, want)
	}

	t.Setenv("TENANT_FAKE_DOCKER_PS", "")
	if found, failed, err := StopAllContainers(context.Background()); err != nil || found != 0 || failed != 0 {
		t.Fatalf("nothing to stop = (%d, %d, %v)", found, failed, err)
	}
}

func TestSweepContainers_StalledCLIIsBounded(t *testing.T) {
	b, logPath := fakeDocker(t)
	t.Setenv("TENANT_FAKE_DOCKER_STALL", "ps")
	oldControl, oldSweep := controlTimeout, sweepTimeout
	controlTimeout, sweepTimeout = 300*time.Millisecond, 2*time.Second
	SetContainerDefaults(ContainerOptions{CLI: b.cli, Endpoint: b.explicitEP, Instance: b.instance})
	t.Cleanup(func() {
		controlTimeout, sweepTimeout = oldControl, oldSweep
		SetContainerDefaults(ContainerOptions{})
	})
	start := time.Now()
	n, err := SweepContainers(context.Background())
	if took := time.Since(start); took > 10*time.Second {
		t.Fatalf("the sweep took %s with a stalled CLI; it must give up at its deadline", took)
	}
	if n != 0 || !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "did not answer") {
		t.Fatalf("SweepContainers = (%d, %v), want (0, an error saying the CLI did not answer)", n, err)
	}
	for _, c := range readCalls(t, logPath) {
		if len(c.argv) > 2 && c.argv[2] == "rm" {
			t.Fatalf("the sweep removed a container after the listing stalled: %q", c.argv)
		}
	}
}

func TestSweepContainers_StalledListingIsReportedWhenTheProbeFails(t *testing.T) {
	b, _ := fakeDocker(t)
	t.Setenv("TENANT_FAKE_DOCKER_STALL", "ps")
	t.Setenv("TENANT_FAKE_DOCKER_NOSECCOMP", "1")
	oldControl, oldSweep := controlTimeout, sweepTimeout
	controlTimeout, sweepTimeout = 300*time.Millisecond, 5*time.Second
	SetContainerDefaults(ContainerOptions{CLI: b.cli, Endpoint: b.explicitEP, Instance: b.instance})
	t.Cleanup(func() {
		controlTimeout, sweepTimeout = oldControl, oldSweep
		SetContainerDefaults(ContainerOptions{})
	})
	if n, err := SweepContainers(context.Background()); n != 0 || !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "did not answer") {
		t.Fatalf("SweepContainers = (%d, %v), want the stalled listing reported whatever the probe says", n, err)
	}
}

func TestProbeCallsAStalledVersionCheckStuckNotStopped(t *testing.T) {
	b, _ := fakeDocker(t)
	t.Setenv("TENANT_FAKE_DOCKER_STALL", "version")
	oldControl := controlTimeout
	controlTimeout = 300 * time.Millisecond
	t.Cleanup(func() { controlTimeout = oldControl })
	_, err := b.facts(context.Background())
	var u *Unavailable
	if !errors.As(err, &u) || u.Fix != fixStuckEngine || !errors.Is(err, context.DeadlineExceeded) || engineNotRunning(err) {
		t.Fatalf("a stalled version check = %v, want a stuck engine, never a stopped one", err)
	}
}

func TestSweepContainers_NoEngineRunningIsNotAnError(t *testing.T) {
	b, _ := fakeDocker(t)
	SetContainerDefaults(ContainerOptions{CLI: b.cli, Endpoint: b.explicitEP, Instance: b.instance})
	t.Cleanup(func() { SetContainerDefaults(ContainerOptions{}) })
	t.Setenv("TENANT_FAKE_DOCKER_DOWN", "1")
	if n, err := SweepContainers(context.Background()); n != 0 || err != nil {
		t.Fatalf("SweepContainers with no engine running = (%d, %v), want (0, nil)", n, err)
	}
}

func TestSweepContainers_NoCLIIsNotAnError(t *testing.T) {
	SetContainerDefaults(ContainerOptions{CLI: "definitely-not-a-docker-binary-" + t.Name()})
	t.Cleanup(func() { SetContainerDefaults(ContainerOptions{}) })
	if n, err := SweepContainers(context.Background()); n != 0 || err != nil {
		t.Fatalf("SweepContainers = (%d, %v), want (0, nil)", n, err)
	}
}

func TestFor_ContainerUsesTheProcessDefaults(t *testing.T) {
	SetContainerDefaults(ContainerOptions{Instance: "inst-from-defaults", Endpoint: "npipe:////./pipe/" + t.Name()})
	t.Cleanup(func() { SetContainerDefaults(ContainerOptions{}) })
	be, err := For("container")
	if err != nil {
		t.Fatal(err)
	}
	b, ok := be.(*containerBackend)
	if !ok {
		t.Fatalf("For(container) = %T", be)
	}
	if b.instance != "inst-from-defaults" || b.explicitEP != "npipe:////./pipe/"+t.Name() {
		t.Fatalf("For(container) built instance %q endpoint %q, want the process defaults", b.instance, b.explicitEP)
	}
	if sweep := Container(containerDefaults()); sweep.instance != b.instance {
		t.Fatalf("the sweep looks for %q but commands are labelled %q", sweep.instance, b.instance)
	}
}

func TestFakeDocker_RefusalsCarryAFix(t *testing.T) {
	fix := func(err error) string {
		var u *Unavailable
		if errors.As(err, &u) {
			return u.Fix
		}
		return ""
	}
	ctx := context.Background()

	missing := Container(ContainerOptions{CLI: "definitely-not-a-docker-binary-" + t.Name()})
	if err := missing.Available(ctx); fix(err) != fixInstallEngine {
		t.Errorf("no CLI: %v, fix %q", err, fix(err))
	}

	b, _ := fakeDocker(t)
	t.Setenv("TENANT_FAKE_DOCKER_ENGINE", "20.10.0")
	if err := b.Available(ctx); fix(err) != fixFloors {
		t.Errorf("below the floor: %v, fix %q", err, fix(err))
	}

	b2, _ := fakeDocker(t)
	b2.explicitEP = "npipe:////./pipe/" + t.Name() + "-plain"
	b2.cache = sharedProbeCache(b2.cli + "\x00" + b2.explicitEP)
	t.Setenv("TENANT_FAKE_DOCKER_ENGINE", "")
	plaintextDaemonAnswers = func(context.Context) bool { return true }
	if err := b2.Available(ctx); fix(err) != fixPlaintext {
		t.Errorf("plaintext daemon: %v, fix %q", err, fix(err))
	}
	plaintextDaemonAnswers = func(context.Context) bool { return false }

	b3, _ := fakeDocker(t)
	b3.explicitEP = "npipe:////./pipe/" + t.Name() + "-stuck"
	b3.cache = sharedProbeCache(b3.cli + "\x00" + b3.explicitEP)
	t.Setenv("TENANT_FAKE_DOCKER_STALL", "run")
	old := containerCheckTimeout
	containerCheckTimeout = 400 * time.Millisecond
	t.Cleanup(func() { containerCheckTimeout = old })
	if err := b3.Available(ctx); fix(err) != fixStuckEngine {
		t.Errorf("cannot start a container: %v, fix %q", err, fix(err))
	}
}

func TestGrantOverlapsDeny_NotYetExistingGrantBehindALink(t *testing.T) {
	root := t.TempDir()
	real := filepath.Join(root, "real")
	if err := os.MkdirAll(filepath.Join(real, "protected"), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, grant := range []string{filepath.Join(real, "protected"), filepath.Join(real, "protected", "later", "deeper")} {
		if _, _, bad := GrantOverlapsDeny([]string{grant}, []string{filepath.Join(real, "protected")}); !bad {
			t.Errorf("grant %s was not seen to overlap the deny root", grant)
		}
	}
	if _, _, bad := GrantOverlapsDeny([]string{filepath.Join(real, "elsewhere", "later")}, []string{filepath.Join(real, "protected")}); bad {
		t.Error("an unrelated folder that does not exist yet was called an overlap")
	}
	link := filepath.Join(root, "link")
	if err := os.Symlink(real, link); err != nil {
		t.Skipf("no symlink on this machine: %v", err)
	}
	for _, grant := range []string{filepath.Join(link, "protected"), filepath.Join(link, "protected", "later")} {
		if _, _, bad := GrantOverlapsDeny([]string{grant}, []string{filepath.Join(real, "protected")}); !bad {
			t.Errorf("grant %s (through a link) was not seen to overlap the deny root", grant)
		}
	}
	if got, want := canonForCompare(filepath.Join(link, "protected", "later")), filepath.Join(canonForCompare(real), "protected", "later"); got != want {
		t.Errorf("canonForCompare through a link = %s, want %s", got, want)
	}
}

func TestInstanceID(t *testing.T) {
	a := InstanceID(filepath.Join("C:\\", "Users", "u", "AppData", "tenant"))
	b := InstanceID(filepath.Join("C:\\", "Users", "u", "AppData", "tenant"))
	c := InstanceID(filepath.Join("C:\\", "Users", "v", "AppData", "tenant"))
	if a != b || a == c || !strings.HasPrefix(a, "inst-") {
		t.Fatalf("InstanceID not stable per data dir: %q %q %q", a, b, c)
	}
	if _, err := json.Marshal(a); err != nil {
		t.Fatal(err)
	}
}

func TestFakeDocker_RunGrantedAsStartsTheRunItHashed(t *testing.T) {
	b, logPath := fakeDocker(t)
	ctx := context.Background()
	dir := t.TempDir()
	cmd := Command{Shell: "touch x"}
	pol := Policy{Network: NetNone, Enforce: true}
	refused := Result{ExitCode: 1, Violations: []Violation{{Kind: "filesystem", Detail: "read-only", Path: dir}}}
	runs := func() (n int, last []string) {
		for _, c := range readCalls(t, logPath) {
			if isCheckRun(c.argv) {
				continue
			}
			for i, a := range c.argv {
				if a == "run" && i <= 8 {
					n, last = n+1, c.argv
					break
				}
			}
		}
		return n, last
	}

	t.Setenv("TENANT_FAKE_DOCKER_IMAGE_ID", "sha256:aaaa")
	approved, err := b.GrantedRunHash(ctx, cmd, pol, refused)
	if err != nil {
		t.Fatalf("GrantedRunHash: %v", err)
	}
	res, err := b.RunGrantedAs(ctx, cmd, pol, refused, approved)
	if err != nil {
		t.Fatalf("RunGrantedAs with the approved digest: %v", err)
	}
	n, argv := runs()
	if n != 1 {
		t.Fatalf("containers started = %d, want 1", n)
	}
	if !slices.Contains(argv, "sha256:aaaa") || slices.Contains(argv, b.image) {
		t.Errorf("the re-run must name the image by the hashed id, not by its tag: %q", argv)
	}
	if c := res.Confinement; c == nil || c.Image != b.image || c.ImageID != "sha256:aaaa" {
		t.Errorf("the record must keep the tag and the id it ran: %+v", res.Confinement)
	}

	t.Setenv("TENANT_FAKE_DOCKER_IMAGE_ID", "sha256:bbbb")
	if _, err := b.RunGrantedAs(ctx, cmd, pol, refused, approved); !errors.Is(err, errApprovalStale) {
		t.Errorf("a moved tag: err = %v, want the stale-approval refusal", err)
	}
	t.Setenv("TENANT_FAKE_DOCKER_IMAGE_ID", "sha256:aaaa")
	for _, bad := range []string{"", "not-the-digest"} {
		if _, err := b.RunGrantedAs(ctx, cmd, pol, refused, bad); !errors.Is(err, errApprovalStale) {
			t.Errorf("approved=%q: err = %v, want the stale-approval refusal", bad, err)
		}
	}
	if _, err := b.RunGrantedAs(ctx, Command{Shell: "touch y"}, pol, refused, approved); !errors.Is(err, errApprovalStale) {
		t.Errorf("another command under the same approval: err = %v", err)
	}
	if n, _ := runs(); n != 1 {
		t.Errorf("containers started = %d after the refused re-runs, want still 1", n)
	}
}

func TestFakeDocker_FullRunsOnTenantsOwnNetwork(t *testing.T) {
	b, logPath := fakeDocker(t)
	ctx := context.Background()
	count := func(sub ...string) (n int, last []string) {
		for _, c := range readCalls(t, logPath) {
			joined := "\x00" + strings.Join(c.argv, "\x00") + "\x00"
			if strings.Contains(joined, "\x00"+strings.Join(sub, "\x00")+"\x00") {
				n, last = n+1, c.argv
			}
		}
		return n, last
	}
	work := t.TempDir()
	none := Policy{WorkDir: work, Network: NetNone, Enforce: true}
	if _, err := b.Run(ctx, Command{Shell: "echo hi"}, none); err != nil {
		t.Fatalf("a run with no network: %v", err)
	}
	if n, _ := count("network"); n != 0 {
		t.Errorf("a command with no network touched the sandbox network %d time(s)", n)
	}

	full := Policy{WorkDir: work, Network: NetFull, Enforce: true}
	res, err := b.Run(ctx, Command{Shell: "echo hi"}, full)
	if err != nil {
		t.Fatalf("a full run: %v", err)
	}
	n, create := count("network", "create")
	if n != 1 {
		t.Fatalf("network create ran %d time(s), want 1", n)
	}
	joined := strings.Join(create, " ")
	for _, want := range []string{"--driver bridge", "-o com.docker.network.bridge.enable_icc=false", "--label tenant.sandbox=1", sandboxNetwork} {
		if !strings.Contains(joined, want) {
			t.Errorf("network create lacks %q: %s", want, joined)
		}
	}
	if _, run := count("run"); !strings.Contains(strings.Join(run, " "), "--network "+sandboxNetwork) {
		t.Errorf("the full run is not on %s: %q", sandboxNetwork, run)
	}
	if res.Confinement == nil || res.Confinement.Network != sandboxNetwork {
		t.Errorf("the record must name the network: %+v", res.Confinement)
	}

	before, _ := count("network")
	if _, err := b.Run(ctx, Command{Shell: "echo hi"}, full); err != nil {
		t.Fatal(err)
	}
	if after, _ := count("network"); after != before {
		t.Errorf("the second full run made %d more network call(s)", after-before)
	}
}

func TestFakeDocker_AnOpenNetworkOfThatNameIsRefused(t *testing.T) {
	b, logPath := fakeDocker(t)
	t.Setenv("TENANT_FAKE_DOCKER_NET", "open")
	res, err := b.Run(context.Background(), Command{Shell: "echo hi"}, Policy{WorkDir: t.TempDir(), Network: NetFull, Enforce: true})
	var u *Unavailable
	if err == nil || !errors.As(err, &u) || !strings.Contains(err.Error(), "can reach each other") || !strings.Contains(u.Fix, "docker network rm "+sandboxNetwork) {
		t.Fatalf("an open network must refuse the run with its fix: %v", err)
	}
	if len(res.Violations) != 1 || res.Violations[0].Kind != "policy" {
		t.Errorf("the refusal must be a policy violation: %+v", res.Violations)
	}
	for _, c := range readCalls(t, logPath) {
		if isCheckRun(c.argv) {
			if !strings.Contains(strings.Join(c.argv, " "), "--network none") {
				t.Errorf("the container check must run with no network: %q", c.argv)
			}
			continue
		}
		for i, a := range c.argv {
			if i <= 8 && (a == "run" || a == "create") {
				t.Errorf("nothing may be started or created on a network that is not Tenant's: %q", c.argv)
			}
		}
	}
}

func isCheckRun(argv []string) bool {
	return slices.Contains(argv, containerCheckCommand) || slices.Contains(argv, containerIDFilesCommand)
}

func TestFakeDocker_ANetworkThatCannotBeMadeRefusesTheRun(t *testing.T) {
	b, _ := fakeDocker(t)
	t.Setenv("TENANT_FAKE_DOCKER_NET", "nocreate")
	_, err := b.Run(context.Background(), Command{Shell: "echo hi"}, Policy{WorkDir: t.TempDir(), Network: NetFull, Enforce: true})
	var u *Unavailable
	if err == nil || !errors.As(err, &u) || !strings.Contains(err.Error(), "could not create the sandbox network") {
		t.Fatalf("err = %v, want the create failure", err)
	}
}
