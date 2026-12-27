package main

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"tenant/internal/lifecycle"
	"tenant/internal/logs"
	"tenant/internal/logs/catalog"
	"tenant/internal/logs/event"
	"tenant/internal/logs/store"
	"tenant/internal/model"
	"tenant/internal/procprotect"
)

var realBuiltinExec func() (backend, why string)

func TestMain(m *testing.M) {
	if mode, is := os.LookupEnv("TENANT_WORK_CHILD"); is {
		workChild(mode, os.Getenv("TENANT_WORK_SEEN"))
		os.Exit(0)
	}
	if was, code := runSessionWatcher(); was {
		os.Exit(code)
	}
	if len(os.Args) == 2 && os.Args[1] == "__console-anchor" {
		procprotect.Protect()
	}
	if len(os.Args) >= 3 && os.Args[1] == "__relay" {
		procprotect.Protect()
	}
	if line := os.Getenv("TENANT_MAIN_HELPER"); line != "" {
		os.Args = append(os.Args[:1], strings.Split(line, "\n")...)
		main()
		os.Exit(0)
	}
	if mode := os.Getenv("TENANT_BOOT_HELPER"); mode != "" {
		bootHelper(mode, os.Getenv("TENANT_BOOT_ROOT"))
	}
	consoleDriverIfAsked()
	realBuiltinExec = builtinExec
	builtinExec = func() (string, string) { return "host", "" }
	runCmd = noServiceManager
	childOwnDir = func() (string, error) { return filepath.Join(os.TempDir(), "tenant-tests-no-own-child"), nil }
	childFetchChecksums = func(context.Context, string, string) ([]byte, error) {
		return nil, fmt.Errorf("a test asked a release's repository for its checksums, and no test reaches the network")
	}
	tryQualityModel = func(kind, mdl, endpoint, key string) error { return nil }
	os.Exit(m.Run())
}

func bootHelper(mode, root string) {
	hub, err := logs.Open(root, logs.Options{})
	if err != nil {
		panic(err)
	}
	if _, err := hub.OpenStore(nil); err != nil {
		panic(err)
	}
	life := lifecycle.New(nil)
	defer life.Shutdown()
	toolStats := func() {}
	if mode == "hung-stats" {
		toolStats = func() { select {} }
	}
	onPanic := startBootRecord(hub, life, "helper", toolStats)
	defer onPanic()
	switch mode {
	case "panic":
		go func() { panic("boot helper: boom") }()
		time.Sleep(time.Minute)
	case "panic-main":
		panic("boot helper: boom")
	case "live":
		fmt.Println("ready")
		_, _ = io.Copy(io.Discard, os.Stdin)
	case "clean":
		life.Shutdown()
	case "hung-stats":
		fmt.Println(life.ShutdownWithin(time.Second))
		_ = hub.Close()
	case "hung-intake", "hung-drain", "hung-release":
		prev := logs.Default()
		logs.Install(hub)
		defer logs.Install(prev)
		stage := map[string]lifecycle.Stage{"hung-intake": lifecycle.Intake, "hung-drain": lifecycle.Drain, "hung-release": lifecycle.Release}[mode]
		life.AddFunc(lifecycle.Release, "stores", func() { fmt.Println("stores closed") })
		life.AddFunc(stage, "hangs", func() { select {} })
		err := life.ShutdownWithin(5 * time.Second)
		fmt.Println(err)
		_ = hub.Close()
	}
	os.Exit(0)
}

func bootHelperCmd(mode, root string) *exec.Cmd {
	cmd := exec.Command(os.Args[0], "-test.run=^$")
	cmd.Env = append(os.Environ(), "TENANT_BOOT_HELPER="+mode, "TENANT_BOOT_ROOT="+root)
	return cmd
}

func openBootTestHub(t *testing.T, root string) *logs.Hub {
	t.Helper()
	hub, err := logs.Open(root, logs.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := hub.OpenStore(nil); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = hub.Close() })
	return hub
}

func criticalEntries(hub *logs.Hub) []logs.Entry {
	var out []logs.Entry
	es, _ := hub.Snapshot()
	for _, e := range es {
		if e.Level == logs.LevelCritical {
			out = append(out, e)
		}
	}
	return out
}

func awaitDeadBootReport(t *testing.T, hub *logs.Hub) logs.Entry {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); ; {
		_ = hub.CheckBoots(context.Background())
		if got := criticalEntries(hub); len(got) > 0 {
			_ = hub.CheckBoots(context.Background())
			time.Sleep(300 * time.Millisecond)
			if got = criticalEntries(hub); len(got) != 1 {
				t.Fatalf("filed %d times: %+v", len(got), got)
			}
			return got[0]
		}
		if time.Now().After(deadline) {
			t.Fatal("the dead helper was never reported")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func assertEmptyDir(t *testing.T, dir string) {
	t.Helper()
	if ents, _ := os.ReadDir(dir); len(ents) != 0 {
		t.Fatalf("%s still holds %v", dir, ents)
	}
}

func TestBootRecordFilesACrash(t *testing.T) {
	for _, mode := range []string{"panic", "panic-main"} {
		t.Run(mode, func(t *testing.T) {
			root := t.TempDir()
			cmd := bootHelperCmd(mode, root)
			if out, err := cmd.CombinedOutput(); err == nil {
				t.Fatalf("helper did not crash:\n%s", out)
			}
			ents, _ := os.ReadDir(filepath.Join(root, "crash"))
			if len(ents) != 1 {
				t.Fatalf("crash files = %v, want one", ents)
			}
			id := strings.TrimSuffix(ents[0].Name(), ".txt")
			dump, _ := os.ReadFile(filepath.Join(root, "crash", ents[0].Name()))
			if !strings.Contains(string(dump), "boot helper: boom") || !strings.Contains(string(dump), "goroutine ") {
				t.Fatalf("crash file lacks the panic and its stacks:\n%s", dump)
			}

			hub := openBootTestHub(t, root)
			hub.Start(context.Background())
			for _, s := range hub.Sources() {
				if s.Name == "crash" || s.Name == "boots" {
					t.Fatalf("%s/ is read as a log source", s.Name)
				}
			}
			e := awaitDeadBootReport(t, hub)
			if e.Source != "system" || e.Field("event") != "system/4" || !strings.HasPrefix(e.Msg, "The previous run crashed: panic: boot helper: boom") ||
				e.Field("severity") != "critical" || e.Field("pid") != strconv.Itoa(cmd.Process.Pid) || e.Field("role") != "helper" {
				t.Fatalf("crash event = %+v", e)
			}
			if !strings.Contains(e.Field("stack"), "goroutine ") {
				t.Fatalf("event lacks the stacks: %q", e.Field("stack"))
			}
			moved := filepath.Join(root, "system", "crash-"+id+".txt")
			if b, err := os.ReadFile(moved); e.Field("file") != moved || err != nil || string(b) != string(dump) {
				t.Fatalf("whole dump not kept at %s (event file=%q, err=%v)", moved, e.Field("file"), err)
			}
			var disk []byte
			days, _ := os.ReadDir(filepath.Join(root, "system"))
			for _, d := range days {
				if strings.HasSuffix(d.Name(), ".log") {
					b, _ := os.ReadFile(filepath.Join(root, "system", d.Name()))
					disk = append(disk, b...)
				}
			}
			if !strings.Contains(string(disk), "ERROR [system] The previous run crashed") || !strings.Contains(string(disk), "severity=critical") {
				t.Fatalf("system log:\n%s", disk)
			}
			assertEmptyDir(t, filepath.Join(root, "crash"))
			assertEmptyDir(t, filepath.Join(root, "boots"))
		})
	}
}

func TestBootRecordReportsAKilledProcessButNeverALiveOne(t *testing.T) {
	root := t.TempDir()
	cmd := bootHelperCmd("live", root)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = stdin.Close(); _ = cmd.Process.Kill(); _ = cmd.Wait() })
	if line, err := bufio.NewReader(stdout).ReadString('\n'); err != nil || strings.TrimSpace(line) != "ready" {
		t.Fatalf("helper did not come up: %q %v", line, err)
	}
	ents, _ := os.ReadDir(filepath.Join(root, "boots"))
	if len(ents) != 1 {
		t.Fatalf("boots/ = %v, want the helper's lock", ents)
	}
	id := strings.TrimSuffix(ents[0].Name(), ".lock")

	hub := openBootTestHub(t, root)
	st, err := store.Open(filepath.Join(root, "logbook.db"), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	lastYear := time.Now().AddDate(-1, 0, 0)
	if err := st.Heartbeat(context.Background(), id, lastYear); err != nil {
		t.Fatal(err)
	}
	_ = hub.CheckBoots(context.Background())
	time.Sleep(300 * time.Millisecond)
	if got := criticalEntries(hub); len(got) != 0 {
		t.Fatalf("a live process was reported dead: %+v", got)
	}
	for deadline := time.Now().Add(10 * time.Second); ; {
		if last, _ := st.LastEvent(context.Background(), id, time.Time{}); time.Since(last) < time.Minute {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the helper's start-up events never reached the store")
		}
		time.Sleep(20 * time.Millisecond)
	}

	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = cmd.Wait()
	e := awaitDeadBootReport(t, hub)
	last, _ := time.Parse(time.RFC3339Nano, e.Field("last"))
	if !strings.HasPrefix(e.Msg, "The previous run ended unexpectedly") || e.Field("event") != "system/3" || e.Field("severity") != "critical" ||
		e.Field("pid") != strconv.Itoa(cmd.Process.Pid) || e.Field("role") != "helper" || e.Field("stack") != "" || e.Field("boot") != id ||
		time.Since(last) > time.Minute {
		t.Fatalf("unexpected-end event = %+v", e)
	}
	assertEmptyDir(t, filepath.Join(root, "crash"))
	assertEmptyDir(t, filepath.Join(root, "boots"))
}

func TestBootRecordCleanStopIsNotReported(t *testing.T) {
	root := t.TempDir()
	if out, err := bootHelperCmd("clean", root).CombinedOutput(); err != nil {
		t.Fatalf("helper: %v\n%s", err, out)
	}
	assertEmptyDir(t, filepath.Join(root, "crash"))
	assertEmptyDir(t, filepath.Join(root, "boots"))
	hub := openBootTestHub(t, root)
	_ = hub.CheckBoots(context.Background())
	time.Sleep(300 * time.Millisecond)
	if got := criticalEntries(hub); len(got) != 0 {
		t.Fatalf("a clean stop was reported: %+v", got)
	}
}

func TestBootRecordIsWrittenWhenAStepHangs(t *testing.T) {
	for _, stage := range []string{"intake", "drain", "release"} {
		t.Run(stage, func(t *testing.T) {
			root := t.TempDir()
			out, err := bootHelperCmd("hung-"+stage, root).CombinedOutput()
			if err != nil {
				t.Fatalf("helper: %v\n%s", err, out)
			}
			if said := string(out); strings.Contains(said, "stores closed") ||
				!strings.Contains(said, stage+"/hangs: timed out") || !strings.Contains(said, "release/stores: skipped") {
				t.Errorf("the stop said:\n%s", said)
			}
			assertEmptyDir(t, filepath.Join(root, "boots"))
			hub := openBootTestHub(t, root)
			_ = hub.CheckBoots(context.Background())
			time.Sleep(300 * time.Millisecond)
			if got := criticalEntries(hub); len(got) != 0 {
				t.Errorf("the next start reports %+v", got)
			}

			st, err := store.Open(filepath.Join(root, "logbook.db"), store.Options{})
			if err != nil {
				t.Fatal(err)
			}
			defer st.Close()
			evs, _, _, err := st.Since(context.Background(), store.Cursor{}, 0)
			if err != nil {
				t.Fatal(err)
			}
			filed := map[uint32]bool{}
			for _, e := range evs {
				if e.Provider == "system" {
					filed[e.ID] = true
				}
			}
			if !filed[2021] || !filed[2022] || filed[catalog.StoppedOK.Spec().ID] {
				t.Errorf("the log book must name the abandoned (2021) and the skipped (2022) step and no clean stop: %v", filed)
			}
		})
	}
}

func TestBootRecordIsWrittenWhenTheToolStatsHang(t *testing.T) {
	root := t.TempDir()
	out, err := bootHelperCmd("hung-stats", root).CombinedOutput()
	if err != nil || !strings.Contains(string(out), "record/tool stats: timed out") || strings.Contains(string(out), "skipped") {
		t.Fatalf("the stop said: %v\n%s", err, out)
	}
	assertEmptyDir(t, filepath.Join(root, "boots"))
	hub := openBootTestHub(t, root)
	_ = hub.CheckBoots(context.Background())
	time.Sleep(300 * time.Millisecond)
	if got := criticalEntries(hub); len(got) != 0 {
		t.Errorf("the next start reports %+v", got)
	}
}

func TestBootRecordLogBookReleasedLast(t *testing.T) {
	root := t.TempDir()
	hub := openBootTestHub(t, root)
	prev := logs.Default()
	logs.Install(hub)
	t.Cleanup(func() { logs.Install(prev) })
	life := lifecycle.New(nil)
	defer startBootRecord(hub, life, "tui", func() {})()
	life.AddFunc(lifecycle.Release, "stores", func() {})
	life.AddFunc(lifecycle.Release, "tool mux", func() {})
	steps := life.Steps()
	if want := []string{"release/tool mux", "release/stores", "record/boot record", "record/log book", "record/tool stats"}; !slices.Equal(steps[len(steps)-5:], want) {
		t.Fatalf("steps = %v, want them to end %v", steps, want)
	}
	_ = life.Shutdown()
	catalog.StoppedOK.Log(context.Background(), "uptime", time.Second)
	_ = hub.Close()

	st, err := store.Open(filepath.Join(root, "logbook.db"), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	var shutdownEnded, stopped bool
	for cur := (store.Cursor{}); ; {
		evs, next, _, err := st.Since(context.Background(), cur, 0)
		if err != nil {
			t.Fatal(err)
		}
		if len(evs) == 0 {
			break
		}
		for _, e := range evs {
			shutdownEnded = shutdownEnded || e.Provider == "system" && e.ID == 20 && e.Opcode == event.OpStop
			stopped = stopped || e.Provider == "system" && e.ID == catalog.StoppedOK.Spec().ID
		}
		cur = next
	}
	if !shutdownEnded || !stopped {
		t.Errorf("logbook.db lacks the shutdown's end (%v) or StoppedOK (%v)", shutdownEnded, stopped)
	}
	if open, _ := st.Unfinished(context.Background(), ""); len(open) != 0 {
		t.Errorf("the boot record was not marked clean: %+v", open)
	}
}

func TestSpawnRoleSafelyLogsThePanic(t *testing.T) {
	hub := logs.NewMemory(10)
	prev := logs.Default()
	logs.Install(hub)
	t.Cleanup(func() { logs.Install(prev) })
	role, ok := spawnRoleSafely(context.Background(), func(context.Context, string) (model.Role, bool) { panic("classifier bug") }, "task")
	es, _ := hub.Snapshot()
	if role != "" || ok || len(es) != 1 || es[0].Field("panic") != "classifier bug" || !strings.Contains(es[0].Field("stack"), "spawnRoleSafely") {
		t.Fatalf("role=%q ok=%v entries=%+v", role, ok, es)
	}
}
