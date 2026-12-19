package main

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"tenant/internal/control"
	"tenant/internal/fleet"
	"tenant/internal/selfupdate"
	"tenant/internal/version"
)

const e2eMark = "\nTENANT-E2E-BUILD "

func e2eReadMark() (ver, behave string) {
	exe, err := os.Executable()
	if err != nil {
		return "", ""
	}
	f, err := os.Open(exe)
	if err != nil {
		return "", ""
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil || fi.Size() < 256 {
		return "", ""
	}
	tail := make([]byte, 256)
	if _, err := f.ReadAt(tail, fi.Size()-256); err != nil {
		return "", ""
	}
	i := bytes.LastIndex(tail, []byte(e2eMark))
	if i < 0 {
		return "", ""
	}
	for _, kv := range strings.Fields(string(tail[i+len(e2eMark):])) {
		k, v, _ := strings.Cut(kv, "=")
		switch k {
		case "version":
			ver = v
		case "behave":
			behave = v
		}
	}
	return ver, behave
}

func e2eUpdateSeams(spec e2eSpec) {
	ver, behave := e2eReadMark()
	if ver != "" {
		version.Version = ver
	}
	if v := os.Getenv("TENANT_E2E_RELEASE_API"); v != "" {
		fleetReleaseAPI, updateAPIBase = v, v
	}
	if d, err := time.ParseDuration(os.Getenv("TENANT_E2E_UPDATE_HEALTH")); err == nil {
		updateHealth, updatePoll = d, 200*time.Millisecond
	}
	helper := func(ctx context.Context, exe string, sub e2eSpec) *exec.Cmd {
		raw, _ := json.Marshal(sub)
		cmd := exec.CommandContext(ctx, exe, "-test.run=^TestFleetE2EProcess$")
		cmd.Env = append(os.Environ(), e2eProcEnv+"="+base64.RawURLEncoding.EncodeToString(raw))
		hideWindow(cmd)
		return cmd
	}
	updateSmoke = func(ctx context.Context, staged string) *exec.Cmd {
		return helper(ctx, staged, e2eSpec{Argv: []string{"version", "--protection"}})
	}
	updateCommand = func(exe string, args []string) *exec.Cmd {
		return helper(context.Background(), exe, e2eSpec{Env: spec.Env, Argv: append([]string{"update"}, args...)})
	}
	serveCommand = func(ctx context.Context, exe string, args []string) *exec.Cmd {
		sub := spec
		sub.Argv, sub.Hold = append([]string{"serve"}, args...), false
		if i := slices.Index(sub.Argv, "--backend"); spec.Model && i > 0 {
			sub.Argv = sub.Argv[:i]
		}
		return helper(ctx, exe, sub)
	}
	if len(spec.Argv) > 0 && spec.Argv[0] == "serve" && behave == "exit" {
		fmt.Fprintln(os.Stderr, "e2e build "+ver+": serve exits at once")
		os.Exit(1)
	}
	if d, err := time.ParseDuration(os.Getenv("TENANT_E2E_CHILD_HEALTH")); err == nil {
		childUpdateHealth = d
	}
	if d, err := time.ParseDuration(os.Getenv("TENANT_E2E_UPDATE_WAIT")); err == nil {
		fleetUpdateWait = d
	}
	if repo := os.Getenv("TENANT_E2E_CHILD_RELEASE"); repo != "" {
		childReleaseRepo = func() string { return repo }
	}
	if repo := os.Getenv("TENANT_E2E_CHILD_PLAIN"); repo != "" {
		childReleaseRepo = func() string { return repo }
		childFetchChecksums = func(ctx context.Context, _, v string) ([]byte, error) {
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, fleetReleaseAPI+"/published/v"+v+"/checksums.txt", nil)
			if err != nil {
				return nil, err
			}
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				return nil, err
			}
			defer resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				return nil, errors.New(resp.Status)
			}
			return io.ReadAll(io.LimitReader(resp.Body, selfupdate.MaxChecksums))
		}
	}
	if keys := os.Getenv("TENANT_E2E_CHILD_KEYS"); keys != "" {
		version.ReleaseKeys = keys
	}
	childCommand = func(ctx context.Context, exe string, args ...string) *exec.Cmd {
		sub := e2eSpec{Argv: args, Env: spec.Env, Scratch: spec.Scratch, Shipped: spec.Shipped}
		sub.Hold = len(args) >= 2 && args[0] == "child" && args[1] == "run" && !slices.Contains(args, "--trial") && !slices.Contains(args, "--kept")
		raw, _ := json.Marshal(sub)
		cmd := exec.CommandContext(ctx, exe, "-test.run=^TestFleetE2EProcess$")
		cmd.Env = append(os.Environ(), e2eProcEnv+"="+base64.RawURLEncoding.EncodeToString(raw))
		hideWindow(cmd)
		return cmd
	}
	if len(spec.Argv) >= 2 && spec.Argv[0] == "child" && spec.Argv[1] == "run" {
		switch behave {
		case "exit":
			fmt.Fprintln(os.Stderr, "e2e build "+ver+": exits at once")
			os.Exit(1)
		case "hang":
			fmt.Fprintln(os.Stderr, "e2e build "+ver+": runs and never reaches the master")
			_, _ = io.Copy(io.Discard, os.Stdin)
			os.Exit(0)
		}
	}
}

func e2eBuild(t *testing.T, dir, v, behave string) string {
	t.Helper()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	src, err := os.Open(os.Args[0])
	if err != nil {
		t.Fatal(err)
	}
	defer src.Close()
	path := filepath.Join(dir, exeName())
	dst, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o755)
	if err != nil {
		t.Fatal(err)
	}
	_, err = io.Copy(dst, src)
	if err == nil {
		_, err = fmt.Fprintf(dst, "%sversion=%s behave=%s\n", e2eMark, v, behave)
	}
	if cerr := dst.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		t.Fatal(err)
	}
	return path
}

func e2eMarkOf(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	i := bytes.LastIndex(b, []byte(e2eMark+"version="))
	if i < 0 {
		return ""
	}
	v, _, _ := strings.Cut(string(b[i+len(e2eMark)+len("version="):]), " ")
	return v
}

func e2eAtRest(t *testing.T, path string) int64 {
	t.Helper()
	size := func() int64 {
		if fi, err := os.Stat(path); err == nil {
			return fi.Size()
		}
		return 0
	}
	last, since := size(), time.Now()
	for deadline := time.Now().Add(e2eWait); time.Since(since) < time.Second; time.Sleep(50 * time.Millisecond) {
		if now := size(); now != last {
			last, since = now, time.Now()
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s is still changing after %s", path, e2eWait)
		}
	}
	return last
}

type e2eReleases struct {
	t     *testing.T
	dir   string
	srv   *httptest.Server
	lists bool

	mu   sync.Mutex
	tags map[string]bool
}

func newE2EReleases(t *testing.T, dir string) *e2eReleases {
	t.Helper()
	r := &e2eReleases{t: t, dir: dir, tags: map[string]bool{}}
	r.srv = httptest.NewServer(http.HandlerFunc(r.serve))
	t.Cleanup(r.srv.Close)
	return r
}

func (r *e2eReleases) serve(w http.ResponseWriter, req *http.Request) {
	const repo = "/repos/test/tenant/releases/tags/"
	switch {
	case strings.HasPrefix(req.URL.Path, repo):
		tag := strings.TrimPrefix(req.URL.Path, repo)
		r.mu.Lock()
		ok := r.tags[tag]
		r.mu.Unlock()
		if !ok {
			http.NotFound(w, req)
			return
		}
		_ = json.NewEncoder(w).Encode(r.doc(tag))
	case r.lists && (req.URL.Path == "/repos/test/tenant/releases" || req.URL.Path == "/repos/test/tenant/releases/latest"):
		r.mu.Lock()
		docs, latest := []map[string]any{}, ""
		for tag := range r.tags {
			docs = append(docs, r.doc(tag))
			if c, _ := selfupdate.Compare(tag, latest); !selfupdate.Pre(selfupdate.VersionOf(tag)) && (latest == "" || c > 0) {
				latest = tag
			}
		}
		r.mu.Unlock()
		switch {
		case !strings.HasSuffix(req.URL.Path, "/latest"):
			_ = json.NewEncoder(w).Encode(docs)
		case latest == "":
			http.NotFound(w, req)
		default:
			_ = json.NewEncoder(w).Encode(r.doc(latest))
		}
	case strings.HasPrefix(req.URL.Path, "/published/"):
		tag, name, ok := strings.Cut(strings.TrimPrefix(req.URL.Path, "/published/"), "/")
		if !ok || name != "checksums.txt" || strings.Contains(tag, "..") {
			http.NotFound(w, req)
			return
		}
		file := filepath.Join(r.dir, tag, "checksums.published")
		if _, err := os.Stat(file); err != nil {
			file = filepath.Join(r.dir, tag, "checksums.txt")
		}
		http.ServeFile(w, req, file)
	case strings.HasPrefix(req.URL.Path, "/dl/"):
		rest := strings.TrimPrefix(req.URL.Path, "/dl/")
		if strings.Contains(rest, "..") {
			http.NotFound(w, req)
			return
		}
		http.ServeFile(w, req, filepath.Join(r.dir, filepath.FromSlash(rest)))
	default:
		http.NotFound(w, req)
	}
}

func (r *e2eReleases) doc(tag string) map[string]any {
	var assets []map[string]string
	for _, name := range []string{selfupdate.AssetName(selfupdate.VersionOf(tag), runtime.GOOS, runtime.GOARCH), "checksums.txt", selfupdate.SignatureAsset} {
		if _, err := os.Stat(filepath.Join(r.dir, tag, name)); err != nil {
			continue
		}
		assets = append(assets, map[string]string{"name": name, "url": r.srv.URL + "/dl/" + tag + "/" + name})
	}
	return map[string]any{"tag_name": tag, "assets": assets}
}

func (r *e2eReleases) publish(tag, bin string) {
	r.t.Helper()
	dir := filepath.Join(r.dir, tag)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		r.t.Fatal(err)
	}
	name := selfupdate.AssetName(selfupdate.VersionOf(tag), runtime.GOOS, runtime.GOARCH)
	path := filepath.Join(dir, name)
	if err := packRelease(path, bin); err != nil {
		r.t.Fatal(err)
	}
	sum, err := selfupdate.SHA256(path)
	if err != nil {
		r.t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "checksums.txt"), []byte(sum+"  "+name+"\n"), 0o600); err != nil {
		r.t.Fatal(err)
	}
	if strings.HasPrefix(tag, "v6.") && tag != "v6.0.2" {
		sig := projectSign(e2eProjectKey, []byte(sum+"  "+name+"\n"))
		if tag == "v6.0.1" {
			if sig[20] == 'A' {
				sig[20] = 'B'
			} else {
				sig[20] = 'A'
			}
		}
		if err := os.WriteFile(filepath.Join(dir, selfupdate.SignatureAsset), sig, 0o600); err != nil {
			r.t.Fatal(err)
		}
	}
	if tag == "v8.0.1" {
		if err := os.WriteFile(filepath.Join(dir, "checksums.published"), []byte(strings.Repeat("ab", 32)+"  "+name+"\n"), 0o600); err != nil {
			r.t.Fatal(err)
		}
	}
	r.mu.Lock()
	r.tags[tag] = true
	r.mu.Unlock()
}

func packRelease(path, bin string) error {
	src, err := os.Open(bin)
	if err != nil {
		return err
	}
	defer src.Close()
	fi, err := src.Stat()
	if err != nil {
		return err
	}
	out, err := os.Create(path)
	if err != nil {
		return err
	}
	defer out.Close()
	if strings.HasSuffix(path, ".zip") {
		zw := zip.NewWriter(out)
		w, err := zw.CreateHeader(&zip.FileHeader{Name: exeName(), Method: zip.Store})
		if err != nil {
			return err
		}
		if _, err := io.Copy(w, src); err != nil {
			return err
		}
		return zw.Close()
	}
	gz, _ := gzip.NewWriterLevel(out, gzip.BestSpeed)
	tw := tar.NewWriter(gz)
	if err := tw.WriteHeader(&tar.Header{Name: exeName(), Mode: 0o755, Size: fi.Size(), Typeflag: tar.TypeReg}); err != nil {
		return err
	}
	if _, err := io.Copy(tw, src); err != nil {
		return err
	}
	if err := tw.Close(); err != nil {
		return err
	}
	return gz.Close()
}

type e2eUpdateFleet struct {
	h     *e2eHost
	m     *e2eMaster
	wire  *e2eWire
	rel   *e2eReleases
	alpha *e2eChild
	bin   string
}

func newE2EUpdateFleet(t *testing.T) *e2eUpdateFleet {
	t.Helper()
	if testing.Short() {
		t.Skip("starts a master and a machine as processes, and updates the machine")
	}
	f := &e2eUpdateFleet{h: thisHost(t)}
	f.rel = newE2EReleases(t, f.h.join("releases"))
	f.wire = newE2EWire(t)
	f.m = f.h.master(true)
	f.m.env = map[string]string{"TENANT_UPDATE_REPO": "test/tenant", "TENANT_E2E_RELEASE_API": f.rel.srv.URL, "TENANT_E2E_UPDATE_WAIT": "3m"}
	f.m.serve()
	f.m.init(f.wire.addr)
	f.wire.to(f.m.fleet)
	f.alpha = f.machine(t, "alpha", false, "")
	f.bin = f.alpha.host.bin
	return f
}

func (f *e2eUpdateFleet) machine(t *testing.T, name string, release bool, keys string) *e2eChild {
	t.Helper()
	host := *f.h
	host.bin = e2eBuild(t, f.h.join("bin-"+name), "1.0.0", "")
	flags := []string{"--updates", "master"}
	env := map[string]string{"TENANT_E2E_CHILD_HEALTH": "15s"}
	if release {
		flags, env["TENANT_E2E_CHILD_RELEASE"] = nil, "test/tenant"
	}
	switch {
	case keys == e2ePlain, release && keys == "":
		delete(env, "TENANT_E2E_CHILD_RELEASE")
		env["TENANT_E2E_CHILD_PLAIN"], env["TENANT_E2E_RELEASE_API"] = "test/tenant", f.rel.srv.URL
	case keys != "":
		env["TENANT_E2E_CHILD_KEYS"] = keys
	}
	c := f.m.enroll(&host, name, flags...)
	c.env = env
	c.confirm()
	c.run()
	c.state("connected to the master")
	return c
}

const e2ePlain = "no key"

func (f *e2eUpdateFleet) update(args ...string) (string, int) {
	f.m.t.Helper()
	out, errOut, exit := f.m.cli(nil, append(append([]string{"fleet", "update"}, args...), "--hub", f.m.dash)...)
	return out + errOut, exit
}

func (f *e2eUpdateFleet) reported(t *testing.T, id string) string {
	t.Helper()
	var v apiFleet
	if code, body := f.m.api(http.MethodGet, "/api/fleet", nil, &v); code != http.StatusOK {
		t.Fatalf("/api/fleet: %d %s", code, body)
	}
	for _, m := range v.Machines {
		if m.ID == id {
			return m.Reported.Version
		}
	}
	return ""
}

func (f *e2eUpdateFleet) rolledBackTo(t *testing.T, ver, why string) {
	t.Helper()
	f.alpha.state("rolled back")
	st := f.alpha.state("connected to the master")
	if !strings.Contains(st, why) || !strings.Contains(st, "rolled back") {
		t.Errorf("tenant child status after a rollback:\n%s", st)
	}
	if got := e2eMarkOf(t, f.bin); got != ver {
		t.Errorf("the installed binary is marked %q, want %q", got, ver)
	}
	if _, err := os.Stat(childStageDir(f.bin)); err == nil {
		t.Errorf("the unpacked binary is still there after the rollback")
	}
	for deadline := time.Now().Add(e2eWait); f.reported(t, f.alpha.id) != `"`+ver+`"`; time.Sleep(100 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("the master shows alpha on %s, want %q", f.reported(t, f.alpha.id), ver)
		}
	}
}

func TestFleetUpdateRealProcesses(t *testing.T) {
	f := newE2EUpdateFleet(t)
	m, h, alpha := f.m, f.h, f.alpha
	step := func(name string, fn func(t *testing.T)) {
		t.Helper()
		t.Run(name, fn)
		if t.Failed() {
			t.FailNow()
		}
	}
	builds := h.join("builds")

	step("refusals before anything is sent", func(t *testing.T) {
		f.rel.publish("v0.9.0", e2eBuild(t, filepath.Join(builds, "0.9.0"), "0.9.0", ""))
		f.rel.publish("v1.0.0", e2eBuild(t, filepath.Join(builds, "1.0.0"), "1.0.0", ""))
		if out, exit := f.update("alpha", "--version", "v0.9.0"); exit == 0 || !strings.Contains(out, "older than") || !strings.Contains(out, "--allow-older") {
			t.Errorf("a downgrade without the flag: exit %d\n%s", exit, out)
		}
		if out, exit := f.update("alpha", "--version", "v1.0.0"); exit != 0 || !strings.Contains(out, "already runs 1.0.0") {
			t.Errorf("the version it runs: exit %d\n%s", exit, out)
		}
		if out, exit := f.update("alpha", "--version", "banana"); exit == 0 || !strings.Contains(out, "not a version") {
			t.Errorf("a version that is not one: exit %d\n%s", exit, out)
		}
		if out, exit := f.update("nobody"); exit == 0 || !strings.Contains(out, "no machine") {
			t.Errorf("an unknown machine: exit %d\n%s", exit, out)
		}
		if parts, _ := filepath.Glob(filepath.Join(childDataDir(alpha.dir), "update", "*")); len(parts) != 0 {
			t.Errorf("a refused update sent the machine something: %v", parts)
		}
	})

	step("a new binary that exits at once is rolled back", func(t *testing.T) {
		f.rel.publish("v2.0.1", e2eBuild(t, filepath.Join(builds, "2.0.1"), "2.0.1", "exit"))
		out, exit := f.update("alpha", "--version", "v2.0.1")
		if exit == 0 || !strings.Contains(out, "alpha: rolled back to \"1.0.0\"") || !strings.Contains(out, "stopped before it reached the master") {
			t.Errorf("exit %d\n%s", exit, out)
		}
		t.Logf("the update said:\n%s", out)
		f.rolledBackTo(t, "1.0.0", "stopped before it reached the master")
	})

	step("a new binary that never reaches the master is rolled back after N seconds", func(t *testing.T) {
		f.rel.publish("v2.0.2", e2eBuild(t, filepath.Join(builds, "2.0.2"), "2.0.2", "hang"))
		start := time.Now()
		out, exit := f.update("alpha", "--version", "v2.0.2")
		if exit == 0 || !strings.Contains(out, "did not reach the master within 15s") {
			t.Errorf("exit %d\n%s", exit, out)
		}
		if took := time.Since(start); took < 15*time.Second {
			t.Errorf("rolled back after %s, before its 15 s were up", took)
		}
		t.Logf("the update said:\n%s", out)
		f.rolledBackTo(t, "1.0.0", "did not reach the master within 15s")
	})

	var startFile, endFile string
	var started time.Time
	bgRuns := 45 * time.Second
	if raceEnabled {
		bgRuns = 2 * time.Minute
	}
	step("a command is running on the machine when the update starts", func(t *testing.T) {
		startFile, endFile = h.join("bg-start"), h.join("bg-end")
		res, cards := m.one("fleet_exec", map[string]any{"host": "alpha", "command": h.slow(startFile, int(bgRuns/time.Second), endFile, "never-printed"), "background": true}, "approve")
		if len(cards) != 1 || !strings.Contains(res, "background") {
			t.Fatalf("the background command: %d cards\n%s", len(cards), res)
		}
		for deadline := time.Now().Add(e2eWait); ; time.Sleep(50 * time.Millisecond) {
			if _, err := os.Stat(startFile); err == nil {
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("the background command did not start")
			}
		}
		started = time.Now()
	})

	step("an update comes back on the new version", func(t *testing.T) {
		f.rel.publish("v2.0.0", e2eBuild(t, filepath.Join(builds, "2.0.0"), "2.0.0", ""))
		out, exit := f.update("alpha", "--version", "v2.0.0")
		restarted := time.Since(started)
		for _, want := range []string{"alpha: fetching v2.0.0 for " + runtime.GOOS + "/" + runtime.GOARCH, "alpha: fetched tenant_2.0.0_", "verified checksum only",
			"the machine checked its SHA-256 and is applying it. The calls it is running finish first, and new ones wait until it is back. Its background commands end at the restart",
			"alpha: back on the new version 2.0.0"} {
			if !strings.Contains(out, want) {
				t.Errorf("the update's output lacks %q", want)
			}
		}
		if exit != 0 {
			t.Fatalf("exit %d\n%s", exit, out)
		}
		t.Logf("the update said:\n%s", out)
		if st := alpha.state("connected to the master"); !strings.Contains(st, "updated from 1.0.0 to 2.0.0") {
			t.Errorf("tenant child status:\n%s", st)
		}
		if got := e2eMarkOf(t, f.bin); got != "2.0.0" {
			t.Errorf("the installed binary is marked %q", got)
		}
		if got := e2eMarkOf(t, selfupdate.PrevPath(f.bin)); got != "1.0.0" {
			t.Errorf("the previous binary, kept for a rollback, is marked %q", got)
		}
		if got := f.reported(t, alpha.id); got != `"2.0.0"` {
			t.Errorf("the master shows alpha on %s", got)
		}
		res, _ := m.one("fleet_exec", map[string]any{"host": "alpha", "command": h.say("on-the-new-version")}, "approve")
		if !strings.Contains(res, "\non-the-new-version") {
			t.Errorf("a command on the updated machine:\n%s", res)
		}
		if restarted >= bgRuns {
			t.Fatalf("the update took %s and the background command runs for %s: it may have ended by itself, which shows nothing about the restart (see bgRuns)", restarted.Round(time.Second), bgRuns)
		}
		time.Sleep(time.Until(started.Add(bgRuns + 5*time.Second)))
		if _, err := os.Stat(endFile); err == nil {
			t.Errorf("the background command outlived the update (the machine was back %s after the command started, and the command runs for %s)", restarted.Round(time.Second), bgRuns)
		}
	})

	step("an offline machine is refused, and --all goes on past it", func(t *testing.T) {
		beta := f.machine(t, "beta", false, "")
		beta.proc.stop()
		for deadline := time.Now().Add(e2eWait); ; time.Sleep(100 * time.Millisecond) {
			var v apiFleet
			m.api(http.MethodGet, "/api/fleet", nil, &v)
			if i := slices.IndexFunc(v.Machines, func(x apiFleetMachine) bool { return x.ID == beta.id }); i >= 0 && !v.Machines[i].Online {
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("beta is still online")
			}
		}
		out, exit := f.update("--all", "--version", "v2.0.0")
		if exit == 0 || !strings.Contains(out, "alpha: already runs 2.0.0") || !strings.Contains(out, "beta: refused: Nothing was sent: beta is offline") ||
			!strings.Contains(out, "Nothing is queued") || !strings.Contains(out, "1 of 2 machines were not updated") {
			t.Errorf("--all with beta offline: exit %d\n%s", exit, out)
		}
		if out, exit := f.update("beta", "--version", "v2.0.0"); exit == 0 || !strings.Contains(out, "offline") {
			t.Errorf("beta alone: exit %d\n%s", exit, out)
		}
	})

	step("the master is killed mid-transfer and the machine is unharmed", func(t *testing.T) {
		f.rel.publish("v3.0.0", e2eBuild(t, filepath.Join(builds, "3.0.0"), "3.0.0", ""))
		cli := h.start("fleet update", e2eSpec{Argv: []string{"fleet", "update", "alpha", "--version", "v3.0.0", "--hub", m.dash, "--config", m.cfg, "--data", m.data}})
		part := ""
		for deadline := time.Now().Add(e2eWait); part == ""; time.Sleep(10 * time.Millisecond) {
			parts, _ := filepath.Glob(filepath.Join(childDataDir(alpha.dir), "update", "*.part"))
			if len(parts) == 1 {
				if fi, err := os.Stat(parts[0]); err == nil && fi.Size() > 0 {
					part = parts[0]
				}
			}
			if time.Now().After(deadline) {
				t.Fatalf("no piece of the archive arrived\n%s", cli.said())
			}
		}
		m.proc.kill()
		cli.ended("the command line gives up on a master that is gone")
		if alpha.proc.exited() {
			t.Fatalf("the machine's child ended with its master\n%s", alpha.proc.said())
		}
		alpha.state("trying again")
		arrived := e2eAtRest(t, part)
		if got := e2eMarkOf(t, f.bin); got != "2.0.0" {
			t.Errorf("the installed binary is marked %q after a broken transfer", got)
		}
		if st, _, _ := fleet.ReadChildUpdate(alpha.dir); st.State != fleet.UpdateDone || st.To != "2.0.0" {
			t.Errorf("child-update.json after a broken transfer: %+v", st)
		}
		m.serve()
		f.wire.to(m.fleet)
		alpha.state("connected to the master")
		if u := f.lastUpdate(t, alpha.id); u == nil || u.Running || u.Stage != fleetUpdFailed || len(u.Lines) == 0 ||
			!strings.Contains(u.Lines[len(u.Lines)-1], "this Tenant stopped while the archive was on its way to the machine") {
			t.Errorf("the restarted master's record of the update it was killed in: %+v", u)
		}
		if fi, err := os.Stat(part); err != nil || fi.Size() != arrived {
			t.Errorf("the machine held %d bytes when its master was killed, and holds something else now that it is back (%v)", arrived, err)
		}
		out, exit := f.update("alpha", "--version", "v3.0.0")
		if exit != 0 || !strings.Contains(out, "from an earlier try") || !strings.Contains(out, "back on the new version 3.0.0") {
			t.Errorf("the update again: exit %d\n%s", exit, out)
		}
	})

	step("the child is killed mid-apply and comes back on a working binary", func(t *testing.T) {
		f.rel.publish("v4.0.0", e2eBuild(t, filepath.Join(builds, "4.0.0"), "4.0.0", "hang"))
		cli := h.start("fleet update", e2eSpec{Argv: []string{"fleet", "update", "alpha", "--version", "v4.0.0", "--hub", m.dash, "--config", m.cfg, "--data", m.data}})
		for deadline := time.Now().Add(e2eWait); ; time.Sleep(20 * time.Millisecond) {
			if st, _, _ := fleet.ReadChildUpdate(alpha.dir); st.Step == fleet.StepTrial && st.To == "4.0.0" {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("the trial did not start\n%s", cli.said())
			}
		}
		alpha.proc.kill()
		alpha.run()
		why := "interrupted during the trial run"
		if os.Getenv("TENANT_TEST_NO_EXEC") != "" {
			why = "the child was stopped during the trial run"
		}
		f.rolledBackTo(t, "3.0.0", why)
		cli.ended("the command line hears of the rollback")
		if !strings.Contains(cli.out.String(), "alpha: rolled back to \"3.0.0\"") {
			t.Errorf("the command line's account:\n%s", cli.said())
		}
		res, _ := m.one("fleet_exec", map[string]any{"host": "alpha", "command": h.say("after-the-kill")}, "approve")
		if !strings.Contains(res, "\nafter-the-kill") {
			t.Errorf("a command after the rollback:\n%s", res)
		}
	})

	step("an update costs a running call and the next one nothing", func(t *testing.T) {
		f.rel.publish("v3.1.0", e2eBuild(t, filepath.Join(builds, "3.1.0"), "3.1.0", ""))
		slowStart, slowEnd := h.join("call-start"), h.join("call-end")
		var cli *e2eProc
		launched := make(chan struct{})
		go func() {
			defer close(launched)
			for deadline := time.Now().Add(e2eWait); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
				if _, err := os.Stat(slowStart); err == nil {
					cli = h.start("fleet update", e2eSpec{Argv: []string{"fleet", "update", "alpha", "--version", "v3.1.0", "--hub", m.dash, "--config", m.cfg, "--data", m.data}})
					return
				}
			}
		}()
		turn := m.turn(e2eScript(
			e2eCall("fleet_exec", map[string]any{"host": "alpha", "command": h.slow(slowStart, 10, slowEnd, "ran-through-the-update")}),
			e2eCall("fleet_exec", map[string]any{"host": "alpha", "command": h.say("after-the-update")}),
		), func(control.PendingApproval) string { return "approve" })
		<-launched
		if cli == nil {
			t.Fatalf("the slow command did not start\n%s", strings.Join(turn.Results, "\n---\n"))
		}
		cli.ended("the update of a machine that was in the middle of a call")
		out := cli.said()
		t.Logf("the update said:\n%s\nthe turn's results:\n%s", out, strings.Join(turn.Results, "\n---\n"))
		if !strings.Contains(out, "alpha: back on the new version 3.1.0") {
			t.Errorf("the update:\n%s", out)
		}
		if len(turn.Results) != 2 {
			t.Fatalf("the turn was handed %d results", len(turn.Results))
		}
		if !strings.Contains(turn.Results[0], "\nran-through-the-update") {
			t.Errorf("the call that was running when the update came:\n%s", turn.Results[0])
		}
		if _, err := os.Stat(slowEnd); err != nil {
			t.Errorf("the command that was running when the update came did not run to its end: %v", err)
		}
		if !strings.Contains(turn.Results[1], "\nafter-the-update") {
			t.Errorf("the call made while the machine restarted:\n%s", turn.Results[1])
		}
		for i, res := range turn.Results {
			if strings.Contains(res, "offline") || strings.Contains(res, "is not known") {
				t.Errorf("result %d speaks of a machine that was away:\n%s", i+1, res)
			}
		}
		if got := e2eMarkOf(t, f.bin); got != "3.1.0" {
			t.Errorf("the installed binary is marked %q", got)
		}
		alpha.state("connected to the master")
	})

	const devVersion = "3.2.0-dev.20261126193000.e56d774"
	devArchive := filepath.Join(builds, "dev", selfupdate.AssetName(devVersion, runtime.GOOS, runtime.GOARCH))
	step("a build of your own goes to a machine that trusts its master", func(t *testing.T) {
		if err := packRelease(devArchive, e2eBuild(t, filepath.Join(builds, "dev"), devVersion, "")); err != nil {
			t.Fatal(err)
		}
		if out, exit := f.update("alpha", "--build", devArchive, "--version", "v9.9.9"); exit == 0 || !strings.Contains(out, "do not go together") {
			t.Errorf("--build with --version: exit %d\n%s", exit, out)
		}
		if out, exit := f.update("alpha", "--build", f.bin); exit == 0 || !strings.Contains(out, "not a build's archive by its name") {
			t.Errorf("a bare binary as a build: exit %d\n%s", exit, out)
		}
		otherOS := "linux"
		if runtime.GOOS == "linux" {
			otherOS = "darwin"
		}
		wrong := filepath.Join(builds, "dev", selfupdate.AssetName(devVersion, otherOS, runtime.GOARCH))
		if err := os.WriteFile(wrong, []byte("another system's build"), 0o600); err != nil {
			t.Fatal(err)
		}
		if out, exit := f.update("alpha", "--build", wrong); exit == 0 || !strings.Contains(out, "is a build for "+otherOS+"/"+runtime.GOARCH) || !strings.Contains(out, "nothing was sent") {
			t.Errorf("another system's build: exit %d\n%s", exit, out)
		}
		if parts, _ := filepath.Glob(filepath.Join(childDataDir(alpha.dir), "update", "*")); len(parts) != 0 {
			t.Errorf("a refused build sent the machine something: %v", parts)
		}

		out, exit := f.update("alpha", "--build", devArchive)
		t.Logf("the update said:\n%s", out)
		for _, want := range []string{"alpha: sending " + filepath.Base(devArchive), "which no release vouches for",
			"the machine is set to trust this master's hash", "alpha: back on the new version " + devVersion} {
			if !strings.Contains(out, want) {
				t.Errorf("the update's output lacks %q", want)
			}
		}
		if exit != 0 || strings.Contains(out, "fetching") {
			t.Fatalf("exit %d\n%s", exit, out)
		}
		if got := e2eMarkOf(t, f.bin); got != devVersion {
			t.Errorf("the installed binary is marked %q", got)
		}
		if got := f.reported(t, alpha.id); got != fleetQuote(devVersion) {
			t.Errorf("the master shows alpha on %s", got)
		}
		if st := alpha.state("connected to the master"); !strings.Contains(st, "updated from 3.1.0 to "+devVersion) {
			t.Errorf("tenant child status:\n%s", st)
		}
		if out, exit := f.update("alpha", "--build", devArchive); exit != 0 || !strings.Contains(out, "already runs "+devVersion) {
			t.Errorf("the same build again: exit %d\n%s", exit, out)
		}
	})

	step("a machine that carries the project key verifies a release with it", func(t *testing.T) {
		delta := f.machine(t, "delta", true, e2eProjectPub)
		if st, _ := delta.tenant("status"); !strings.Contains(st, "updates:  release") {
			t.Fatalf("delta status:\n%s", st)
		}
		f.rel.publish("v6.0.2", e2eBuild(t, filepath.Join(builds, "6.0.2"), "6.0.2", ""))
		out, exit := f.update("delta", "--version", "v6.0.2")
		if exit == 0 || !strings.Contains(out, "sent no project signature") {
			t.Errorf("an unsigned release to a machine that carries the key: exit %d\n%s", exit, out)
		}
		if parts, _ := filepath.Glob(filepath.Join(childDataDir(delta.dir), "update", "*")); len(parts) != 0 {
			t.Errorf("the refused release left %v on the machine", parts)
		}
		f.rel.publish("v6.0.1", e2eBuild(t, filepath.Join(builds, "6.0.1"), "6.0.1", ""))
		out, exit = f.update("delta", "--version", "v6.0.1")
		if exit == 0 || !strings.Contains(out, "project signature does not verify") {
			t.Errorf("a release whose signature has a byte changed: exit %d\n%s", exit, out)
		}
		if parts, _ := filepath.Glob(filepath.Join(childDataDir(delta.dir), "update", "*")); len(parts) != 0 {
			t.Errorf("the refused release left %v on the machine", parts)
		}
		f.rel.publish("v6.0.0", e2eBuild(t, filepath.Join(builds, "6.0.0"), "6.0.0", ""))
		out, exit = f.update("delta", "--version", "v6.0.0")
		if exit != 0 || !strings.Contains(out, "with the project key its own Tenant carries") || !strings.Contains(out, "back on the new version 6.0.0") {
			t.Errorf("a release signed with the project key: exit %d\n%s", exit, out)
		}
		t.Logf("the update said:\n%s", out)
		if got := f.reported(t, delta.id); got != fleetQuote("6.0.0") {
			t.Errorf("delta reports %s", got)
		}
		out, exit = f.update("delta", "--build", devArchive)
		if exit == 0 || !strings.Contains(out, "the machine refused the update") || !strings.Contains(out, "`tenant child updates master`, run on that machine") {
			t.Errorf("a build to a machine that verifies releases: exit %d\n%s", exit, out)
		}
		if !strings.Contains(out, "or on this machine `tenant child updates master`)") {
			t.Errorf("the machine's reason for refusing was cut:\n%s", out)
		}
		if parts, _ := filepath.Glob(filepath.Join(childDataDir(delta.dir), "update", "*")); len(parts) != 0 {
			t.Errorf("the refused build left %v on the machine", parts)
		}
		if got := f.reported(t, delta.id); got != fleetQuote("6.0.0") {
			t.Errorf("after a refused build delta reports %s", got)
		}
	})

	step("a machine with no key checks the release against the repository itself", func(t *testing.T) {
		epsilon := f.machine(t, "epsilon", true, e2ePlain)
		if st, _ := epsilon.tenant("status"); !strings.Contains(st, "updates:  release") {
			t.Fatalf("epsilon status:\n%s", st)
		}
		f.rel.publish("v8.0.1", e2eBuild(t, filepath.Join(builds, "8.0.1"), "8.0.1", ""))
		out, exit := f.update("epsilon", "--version", "v8.0.1")
		if exit == 0 || !strings.Contains(out, "the machine refused the update") || !strings.Contains(out, "they give another SHA-256") {
			t.Errorf("an archive the repository does not list: exit %d\n%s", exit, out)
		}
		if parts, _ := filepath.Glob(filepath.Join(childDataDir(epsilon.dir), "update", "*")); len(parts) != 0 {
			t.Errorf("the refused release left %v on the machine", parts)
		}
		f.rel.publish("v8.0.0", e2eBuild(t, filepath.Join(builds, "8.0.0"), "8.0.0", ""))
		out, exit = f.update("epsilon", "--version", "v8.0.0")
		if exit != 0 || !strings.Contains(out, "fetched the release's checksums itself") || !strings.Contains(out, "back on the new version 8.0.0") {
			t.Errorf("a release to a machine with no key: exit %d\n%s", exit, out)
		}
		t.Logf("the update said:\n%s", out)
		if got := f.reported(t, epsilon.id); got != fleetQuote("8.0.0") {
			t.Errorf("epsilon reports %s", got)
		}
	})

	step("the master is killed while the machine applies an update, and has its word once both are back", func(t *testing.T) {
		was := e2eMarkOf(t, f.bin)
		f.rel.publish("v7.0.0", e2eBuild(t, filepath.Join(builds, "7.0.0"), "7.0.0", ""))
		cli := h.start("fleet update", e2eSpec{Argv: []string{"fleet", "update", "alpha", "--version", "v7.0.0", "--hub", m.dash, "--config", m.cfg, "--data", m.data}})
		for deadline := time.Now().Add(e2eWait); ; time.Sleep(10 * time.Millisecond) {
			if doc, _, ok := savedDoc(m.data); ok && doc.Machines[alpha.id] != nil && doc.Machines[alpha.id].Stage == fleetUpdApplying && doc.Machines[alpha.id].To == "7.0.0" {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("the master never saved that alpha is applying\n%s", cli.said())
			}
		}
		m.proc.kill()
		cli.ended("the command line gives up on a master that is gone")
		m.serve()
		f.wire.to(m.fleet)
		var u *hubUpdate
		for deadline := time.Now().Add(e2eWait); ; time.Sleep(100 * time.Millisecond) {
			if u = f.lastUpdate(t, alpha.id); u != nil && (u.Stage == fleetUpdDone || u.Stage == fleetUpdRolledBack) {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("the restarted master never recorded how alpha's update went: %+v\n%s", u, alpha.proc.said())
			}
		}
		t.Logf("the restarted master's record:\n%s", strings.Join(u.Lines, "\n"))
		said := strings.Join(u.Lines, "\n")
		if u.Running || !strings.Contains(said, "this Tenant stopped while the machine was applying the update") || !strings.HasPrefix(u.Lines[len(u.Lines)-1], "the machine linked again: ") {
			t.Errorf("the record: %+v", u)
		}
		runs := "7.0.0"
		if u.Stage == fleetUpdRolledBack {
			runs = was
		}
		alpha.state("connected to the master")
		if got := e2eMarkOf(t, f.bin); got != runs {
			t.Errorf("the record says %s and the installed binary is marked %q, want %q", u.Stage, got, runs)
		}
		for deadline := time.Now().Add(e2eWait); f.reported(t, alpha.id) != fleetQuote(runs); time.Sleep(100 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatalf("the record says %s and the master shows alpha on %s, want %q", u.Stage, f.reported(t, alpha.id), runs)
			}
		}
		out, exit := f.update("alpha", "--version", "v7.0.0")
		if u.Stage == fleetUpdDone && (exit != 0 || !strings.Contains(out, "already runs 7.0.0")) {
			t.Errorf("the update again, to a machine that has it: exit %d\n%s", exit, out)
		}
		if u.Stage == fleetUpdRolledBack && (exit != 0 || !strings.Contains(out, "back on the new version 7.0.0")) {
			t.Errorf("the update again, to a machine that rolled back: exit %d\n%s", exit, out)
		}
	})
}

func (f *e2eUpdateFleet) lastUpdate(t *testing.T, id string) *hubUpdate {
	t.Helper()
	var v apiFleet
	if code, body := f.m.api(http.MethodGet, "/api/fleet", nil, &v); code != http.StatusOK {
		t.Fatalf("/api/fleet: %d %s", code, body)
	}
	for _, m := range v.Machines {
		if m.ID == id {
			return m.Update
		}
	}
	return nil
}

var e2eProjectKey, e2eProjectPub = projectKey(6)
