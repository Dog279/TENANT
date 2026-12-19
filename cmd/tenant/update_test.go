package main

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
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

	"tenant/internal/logs/catalog"
	"tenant/internal/logs/event"
	"tenant/internal/logs/event/eventtest"
	"tenant/internal/selfupdate"
	"tenant/internal/version"
)

func buildFakeBin(t *testing.T) []byte {
	t.Helper()
	if testing.Short() {
		t.Skip("builds a helper binary")
	}
	out := filepath.Join(t.TempDir(), exeName())
	cmd := exec.Command("go", "build", "-o", out, "./testdata/fakebin")
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build fakebin: %v\n%s", err, b)
	}
	b, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func releaseArchive(t *testing.T, bin []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	var closers []func() error
	var w io.Writer
	if runtime.GOOS == "windows" {
		zw := zip.NewWriter(&buf)
		f, err := zw.Create(exeName())
		if err != nil {
			t.Fatal(err)
		}
		w, closers = f, []func() error{zw.Close}
	} else {
		gz := gzip.NewWriter(&buf)
		tw := tar.NewWriter(gz)
		if err := tw.WriteHeader(&tar.Header{Name: exeName(), Mode: 0o755, Size: int64(len(bin)), Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		w, closers = tw, []func() error{tw.Close, gz.Close}
	}
	if _, err := w.Write(bin); err != nil {
		t.Fatal(err)
	}
	for _, c := range closers {
		if err := c(); err != nil {
			t.Fatal(err)
		}
	}
	return buf.Bytes()
}

type fakeRelease struct {
	srv     *httptest.Server
	archive []byte
	sums    string
	assets  map[string][]byte

	mu         sync.Mutex
	hubVersion string
	badSums    bool
	auth       []string
	paths      []string
}

func newFakeRelease(t *testing.T, tag string, archive []byte) *fakeRelease {
	t.Helper()
	asset := selfupdate.AssetName(selfupdate.VersionOf(tag), runtime.GOOS, runtime.GOARCH)
	f := &fakeRelease{archive: archive, sums: fmt.Sprintf("%x  %s\n", sha256.Sum256(archive), asset), assets: map[string][]byte{}}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.paths = append(f.paths, r.URL.Path)
		if strings.HasPrefix(r.URL.Path, "/repos/") {
			f.auth = append(f.auth, r.Header.Get("Authorization"))
		}
		hub, bad := f.hubVersion, f.badSums
		f.mu.Unlock()
		list := []map[string]string{
			{"name": asset, "url": f.srv.URL + "/assets/" + asset},
			{"name": "checksums.txt", "url": f.srv.URL + "/assets/checksums.txt"},
		}
		for name := range f.assets {
			list = append(list, map[string]string{"name": name, "url": f.srv.URL + "/assets/" + name})
		}
		switch {
		case r.URL.Path == "/repos/o/r/releases/latest" || r.URL.Path == "/repos/o/r/releases/tags/"+tag:
			_ = json.NewEncoder(w).Encode(map[string]any{"tag_name": tag, "assets": list})
		case r.URL.Path == "/repos/o/r/releases":
			_ = json.NewEncoder(w).Encode([]map[string]any{{"tag_name": "v0.1.0", "assets": []string{}}, {"tag_name": tag, "assets": list},
				{"tag_name": "v99.0.0-alpha.1", "assets": []string{}}})
		case f.assets[strings.TrimPrefix(r.URL.Path, "/assets/")] != nil:
			_, _ = w.Write(f.assets[strings.TrimPrefix(r.URL.Path, "/assets/")])
		case r.URL.Path == "/assets/checksums.txt" || r.URL.Path == "/assets/"+asset:
			if r.Header.Get("Accept") != "application/octet-stream" {
				http.Error(w, "assets are served as octet-stream", http.StatusNotAcceptable)
				return
			}
			if r.URL.Path == "/assets/"+asset {
				_, _ = w.Write(archive)
				return
			}
			sums := f.sums
			if bad {
				sums = "0000" + sums[4:]
			}
			_, _ = io.WriteString(w, sums)
		case r.URL.Path == "/api/status":
			fmt.Fprintf(w, `{"version":%q}`, hub)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func releaseBuild(t *testing.T, v string) {
	t.Helper()
	pv, pd, pr := version.Version, version.Dirty, version.Repo
	version.Version, version.Dirty, version.Repo = v, "false", "o/r"
	t.Cleanup(func() { version.Version, version.Dirty, version.Repo = pv, pd, pr })
	t.Setenv("TENANT_UPDATE_REPO", "")
	t.Setenv("GITHUB_TOKEN", "")
}

type install struct {
	exe, cfg, data string
	restarts       []bool
	out            bytes.Buffer
}

func newInstall(t *testing.T) *install {
	t.Helper()
	root := t.TempDir()
	in := &install{exe: filepath.Join(root, "bin", exeName()), cfg: filepath.Join(root, "cfg"), data: filepath.Join(root, "data")}
	for _, d := range []string{filepath.Dir(in.exe), in.cfg, in.data} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(in.exe, []byte("old binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(in.data, "note.txt"), []byte("keep me"), 0o600); err != nil {
		t.Fatal(err)
	}
	return in
}

func (in *install) env(f *fakeRelease, stdin string) *updateEnv {
	return &updateEnv{c: &commonFlags{cfgDir: in.cfg, dataDir: in.data}, exe: in.exe, apiBase: f.srv.URL, hub: f.srv.URL,
		repo: "o/r", client: f.srv.Client(), stdin: strings.NewReader(stdin), out: &in.out,
		restart: func(_ context.Context, now bool) error { in.restarts = append(in.restarts, now); return nil }}
}

func exitCodeOf(err error) int {
	var ex exitError
	switch {
	case errors.As(err, &ex):
		return ex.code
	case err != nil:
		return 1
	}
	return 0
}

func noSigning(t *testing.T) {
	t.Helper()
	prev := signsBinaries
	signsBinaries = false
	t.Cleanup(func() { signsBinaries = prev })
}

func slowFirstRun(t *testing.T, d string, slow, limit time.Duration) {
	t.Helper()
	t.Setenv("TENANT_FAKE_SLOW", d)
	prevSlow, prevLimit := updateSmokeSlow, updateSmokeLimit
	updateSmokeSlow, updateSmokeLimit = slow, limit
	t.Cleanup(func() { updateSmokeSlow, updateSmokeLimit = prevSlow, prevLimit })
}

func TestUpdateFlow(t *testing.T) {
	noSigning(t)
	bin := buildFakeBin(t)
	archive := releaseArchive(t, bin)
	t.Setenv("TENANT_FAKE_VERSION", "9.9.9")
	prevPoll, prevHealth := updatePoll, updateHealth
	updatePoll, updateHealth = 5*time.Millisecond, 100*time.Millisecond
	t.Cleanup(func() { updatePoll, updateHealth = prevPoll, prevHealth })

	for _, tc := range []struct {
		name                     string
		running                  string
		hub                      string
		opts                     updateOpts
		stdin                    string
		noService                bool
		prep                     func(t *testing.T, f *fakeRelease)
		code                     int
		out                      string
		errText                  string
		swapped                  bool
		prev                     bool
		backup                   bool
		restarts                 []bool
		untouched                bool
		path                     string
		auth                     string
		restartErr               error
		noPrev, marker, failOnce bool
		noHub                    bool
	}{
		{name: "happy path", running: "1.0.0", hub: "9.9.9", opts: updateOpts{yes: true},
			out: "updated 1.0.0 -> 9.9.9", swapped: true, prev: true, backup: true, restarts: []bool{false}},
		{name: "confirmed at the prompt", running: "1.0.0", hub: "9.9.9", stdin: "y\n",
			out: "Update 1.0.0 -> 9.9.9? A backup goes to", swapped: true, prev: true, backup: true, restarts: []bool{false}},
		{name: "declined at the prompt", running: "1.0.0", hub: "9.9.9", stdin: "\n", code: 2, errText: "not confirmed"},
		{name: "no service: the operator restarts", running: "1.0.0", opts: updateOpts{yes: true, now: true}, noService: true,
			out:     "updated 1.0.0 -> 9.9.9; restart Tenant to finish the update. Still running 1.0.0:\n  pid 4312\nScheduled tasks that start this binary",
			swapped: true, prev: true, backup: true},
		{name: "checksum mismatch", running: "1.0.0", hub: "9.9.9", opts: updateOpts{yes: true},
			prep: func(_ *testing.T, f *fakeRelease) { f.badSums = true }, code: 1, errText: "sha256 mismatch"},
		{name: "smoke failure", running: "1.0.0", hub: "9.9.9", opts: updateOpts{yes: true},
			prep: func(t *testing.T, _ *fakeRelease) { t.Setenv("TENANT_FAKE_FAIL", "1") }, code: 1, errText: "smoke test"},
		{name: "a first run that takes long is waited for", running: "1.0.0", hub: "9.9.9", opts: updateOpts{yes: true},
			prep: func(t *testing.T, _ *fakeRelease) { slowFirstRun(t, "1500ms", 100*time.Millisecond, time.Minute) },
			out:  "the new binary has not answered in 100ms, on its first run here: waiting for it, for up to 1m0s in all", swapped: true, prev: true, backup: true, restarts: []bool{false}},
		{name: "a first run that never answers is stopped", running: "1.0.0", hub: "9.9.9", opts: updateOpts{yes: true},
			prep: func(t *testing.T, _ *fakeRelease) { slowFirstRun(t, "1m", 100*time.Millisecond, time.Second) },
			code: 1, errText: "version: it did not answer within 1s and was stopped"},
		{name: "a failed restart rolls back", running: "1.0.0", hub: "9.9.9", opts: updateOpts{yes: true}, restartErr: errors.New("the service manager said no"), failOnce: true,
			code: 1, errText: "the service manager said no; Tenant was not restarted on 9.9.9, so the previous binary was put back, and 1.0.0 was started again; if the new version migrated data, restore with:",
			backup: true, restarts: []bool{false, true}},
		{name: "a failed restart rolls back, and the old binary does not start either", running: "1.0.0", hub: "9.9.9", opts: updateOpts{yes: true}, restartErr: errors.New("the service manager said no"),
			code: 1, errText: "so the previous binary was put back, and starting it failed too (the service manager said no): `tenant service start` starts 1.0.0; if the new version migrated data, restore with:",
			backup: true, restarts: []bool{false, true}},
		{name: "a turn that runs past the wait", running: "1.0.0", hub: "9.9.9", opts: updateOpts{yes: true}, restartErr: notStopped{errStillBusy},
			code: 1, errText: "still busy; use --now; Tenant was not restarted on 9.9.9, so the previous binary was put back: 1.0.0 still runs, and the update can be run again",
			backup: true, restarts: []bool{false}},
		{name: "the wait for the turn is interrupted", running: "1.0.0", hub: "9.9.9", opts: updateOpts{yes: true}, restartErr: notStopped{context.Canceled},
			code: 1, errText: "context canceled; Tenant was not restarted on 9.9.9, so the previous binary was put back: 1.0.0 still runs, and the update can be run again",
			backup: true, restarts: []bool{false}},
		{name: "a failed restart whose rollback fails", running: "1.0.0", hub: "9.9.9", opts: updateOpts{yes: true}, restartErr: errors.New("the service manager said no"), noPrev: true,
			code: 1, errText: "the service manager said no; Tenant was not restarted on 9.9.9, and the previous binary could not be put back (nothing to roll back to",
			swapped: true, backup: true, restarts: []bool{false}, marker: true},
		{name: "no running Tenant to confirm with", running: "1.0.0", opts: updateOpts{yes: true}, noHub: true,
			out: "updated 1.0.0 -> 9.9.9\nnot confirmed: no running Tenant answered at ", swapped: true, prev: true, backup: true, restarts: []bool{false}},
		{name: "health mismatch rolls back", running: "1.0.0", hub: "1.0.0", opts: updateOpts{yes: true},
			code: 1, errText: "rolled the binary back; if the new version migrated data, restore with: tenant service stop && tenant backup restore",
			backup: true, restarts: []bool{false, true}},
		{name: "dev build refused", running: "0.0.1", opts: updateOpts{yes: true}, code: 2, errText: "development build"},
		{name: "dev build with --force", running: "0.0.1", hub: "9.9.9", opts: updateOpts{yes: true, force: true},
			out: "updated 0.0.1 -> 9.9.9", swapped: true, prev: true, backup: true, restarts: []bool{false}},
		{name: "--check: update available", running: "1.0.0", opts: updateOpts{check: true}, code: 10, out: "update available: 1.0.0 -> 9.9.9"},
		{name: "--check: up to date", running: "9.9.9", opts: updateOpts{check: true}, out: "up to date (9.9.9)"},
		{name: "--version pins a tag", running: "1.0.0", opts: updateOpts{check: true, version: "v9.9.9"}, code: 10, path: "/repos/o/r/releases/tags/v9.9.9"},
		{name: "GITHUB_TOKEN is the bearer", running: "1.0.0", opts: updateOpts{check: true},
			prep: func(t *testing.T, _ *fakeRelease) { t.Setenv("GITHUB_TOKEN", "tok") }, code: 10, auth: "Bearer tok"},
		{name: "a release asks for the latest release", running: "1.0.0", opts: updateOpts{check: true}, code: 10, path: "/repos/o/r/releases/latest"},
		{name: "a release candidate takes the newest version of all", running: "9.9.9-rc.1", hub: "9.9.9", opts: updateOpts{yes: true},
			out: "updated 9.9.9-rc.1 -> 9.9.9", swapped: true, prev: true, backup: true, restarts: []bool{false}, path: "/repos/o/r/releases"},
		{name: "a computer on an alpha is offered a later alpha", running: "9.9.9-alpha.1", opts: updateOpts{check: true},
			code: 10, out: "update available: 9.9.9-alpha.1 -> 99.0.0-alpha.1", path: "/repos/o/r/releases"},
		{name: "a computer on a beta is not offered a later alpha", running: "9.9.9-beta.1", opts: updateOpts{check: true},
			code: 10, out: "update available: 9.9.9-beta.1 -> 9.9.9", path: "/repos/o/r/releases"},
		{name: "a computer on a candidate is not offered a later alpha", running: "9.9.9-rc.2", opts: updateOpts{check: true},
			code: 10, out: "update available: 9.9.9-rc.2 -> 9.9.9", path: "/repos/o/r/releases"},
		{name: "a computer on a release is offered releases only", running: "9.9.9", opts: updateOpts{check: true},
			out: "up to date (9.9.9)", path: "/repos/o/r/releases/latest"},
		{name: "--stage alpha on a candidate", running: "9.9.9-rc.2", opts: updateOpts{check: true, stage: "alpha"},
			code: 10, out: "update available: 9.9.9-rc.2 -> 99.0.0-alpha.1", path: "/repos/o/r/releases"},
		{name: "--stage stable on an alpha that is ahead of it", running: "10.0.0-alpha.1", opts: updateOpts{yes: true, stage: "stable"},
			out: "not updated: the newest stable version is v9.9.9, which is not later than the 10.0.0-alpha.1 that runs. To go to it all the same: tenant update --force --version v9.9.9", path: "/repos/o/r/releases/latest"},
		{name: "--stage with a word that is no stage", running: "1.0.0", opts: updateOpts{check: true, stage: "nightly"}, code: 2, errText: "it is stable, rc, beta or alpha"},
		{name: "--stage with --version", running: "1.0.0", opts: updateOpts{check: true, stage: "beta", version: "v9.9.9"}, code: 2, errText: "give one of them"},
		{name: "a newer release than the latest stays", running: "10.0.0", hub: "9.9.9", opts: updateOpts{yes: true},
			out: "up to date (10.0.0; the newest release for it is v9.9.9, which is not a later version)"},
		{name: "a newer candidate than every release stays", running: "10.0.0-rc.1", hub: "9.9.9", opts: updateOpts{yes: true},
			out: "up to date (10.0.0-rc.1; the newest release for it is v9.9.9, which is not a later version)", path: "/repos/o/r/releases"},
		{name: "--check: nothing older is available", running: "10.0.0", opts: updateOpts{check: true}, out: "up to date (10.0.0; the newest release for it is v9.9.9"},
		{name: "a build of one's own of the newest version stays", running: "9.9.9+own", hub: "9.9.9", opts: updateOpts{yes: true},
			out: "up to date (9.9.9+own; the newest release for it is v9.9.9"},
		{name: "an older version by name is refused", running: "10.0.0", hub: "9.9.9", opts: updateOpts{yes: true, version: "v9.9.9"}, code: 2, untouched: true,
			errText: "v9.9.9 is older than the 10.0.0 that runs: nothing was changed. An older version may not read what a newer one wrote. To install it all the same: tenant update --force --version v9.9.9",
			path:    "/repos/o/r/releases/tags/v9.9.9"},
		{name: "an older version by name with --force", running: "10.0.0", hub: "9.9.9", opts: updateOpts{yes: true, force: true, version: "v9.9.9"},
			out: "updated 10.0.0 -> 9.9.9", swapped: true, prev: true, backup: true, restarts: []bool{false}},
		{name: "a version by name that cannot be ordered is refused", running: "nightly", hub: "9.9.9", opts: updateOpts{yes: true, version: "v9.9.9"}, code: 2, untouched: true,
			errText: "v9.9.9 cannot be ordered against the nightly that runs, so it may be older: nothing was changed"},
		{name: "a version by name that cannot be ordered, with --force", running: "nightly", hub: "9.9.9", opts: updateOpts{yes: true, force: true, version: "v9.9.9"},
			out: "updated nightly -> 9.9.9", swapped: true, prev: true, backup: true, restarts: []bool{false}},
		{name: "--check on an older version by name", running: "10.0.0", opts: updateOpts{check: true, version: "v9.9.9"}, untouched: true,
			out: "no update: v9.9.9 is older than the 10.0.0 that runs"},
		{name: "a build of one's own of a version, by that version's name", running: "9.9.9+own", hub: "9.9.9", opts: updateOpts{yes: true, version: "v9.9.9"},
			out: "updated 9.9.9+own -> 9.9.9", swapped: true, prev: true, backup: true, restarts: []bool{false}},
		{name: "the latest release with --force, though it is older", running: "10.0.0", hub: "9.9.9", opts: updateOpts{yes: true, force: true},
			out: "updated 10.0.0 -> 9.9.9", swapped: true, prev: true, backup: true, restarts: []bool{false}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			releaseBuild(t, tc.running)
			f := newFakeRelease(t, "v9.9.9", archive)
			f.hubVersion = tc.hub
			if tc.prep != nil {
				tc.prep(t, f)
			}
			in := newInstall(t)
			u := in.env(f, tc.stdin)
			if tc.restartErr != nil {
				u.restart = func(_ context.Context, now bool) error {
					in.restarts = append(in.restarts, now)
					if tc.noPrev {
						_ = os.Remove(selfupdate.PrevPath(in.exe))
					}
					if tc.failOnce && len(in.restarts) > 1 {
						return nil
					}
					return tc.restartErr
				}
			}
			if tc.noHub {
				u.hub = f.srv.URL + "/nothing-here"
			}
			if tc.noService {
				u.restart = nil
				wasRunning, wasStarters := runningTenant, startersOf
				t.Cleanup(func() { runningTenant, startersOf = wasRunning, wasStarters })
				runningTenant = func(exe string) []string {
					if b, _ := os.ReadFile(exe); string(b) != "old binary" {
						t.Error("what runs the old binary was asked after the swap, when that file has another name")
					}
					return []string{"pid 4312"}
				}
				startersOf = func(context.Context, string) []string { return []string{`\TenantServe  serve --hidden`} }
			}
			ev := captureChannelEvents(t)
			err := runUpdate(context.Background(), u, tc.opts)
			if exitCodeOf(err) != tc.code {
				t.Fatalf("exit %d (%v), want %d\n%s", exitCodeOf(err), err, tc.code, in.out.String())
			}
			n := func(d *event.Def) int { return len(ev.matching(d, "")) }
			started, done, failed := 0, 0, 0
			if tc.backup {
				started, done, failed = 1, 1, 0
				if err != nil {
					done, failed = 0, 1
				}
			}
			if n(catalog.SoftwareUpdated) != started || n(catalog.UpdateStarted) != started || n(catalog.UpdateDone) != done || n(catalog.UpdateFailed) != failed {
				t.Errorf("update events: security %d, started %d, done %d, failed %d; want %d, %d, %d, %d", n(catalog.SoftwareUpdated),
					n(catalog.UpdateStarted), n(catalog.UpdateDone), n(catalog.UpdateFailed), started, started, done, failed)
			}
			for _, e := range ev.matching(catalog.SoftwareUpdated, "") {
				if e.Actor != actorOperator || e.Surface != surfaceCLI || eventField(e, "to").Text() != "9.9.9" {
					t.Errorf("the update's audit record: %s@%s %+v", e.Actor, e.Surface, e.Data)
				}
			}
			if tc.errText != "" && (err == nil || !strings.Contains(err.Error(), tc.errText)) {
				t.Errorf("err = %v, want it to say %q", err, tc.errText)
			}
			if !strings.Contains(in.out.String(), tc.out) {
				t.Errorf("stdout:\n%s\nwant %q", in.out.String(), tc.out)
			}
			got, err := os.ReadFile(in.exe)
			if err != nil {
				t.Fatalf("the binary must exist at every outcome: %v", err)
			}
			if swapped := bytes.Equal(got, bin); swapped != tc.swapped {
				t.Errorf("binary swapped = %v, want %v", swapped, tc.swapped)
			}
			if prev, err := os.ReadFile(selfupdate.PrevPath(in.exe)); (err == nil) != tc.prev || tc.prev && string(prev) != "old binary" {
				t.Errorf(".prev: %q, %v; want present=%v holding the old binary", prev, err, tc.prev)
			}
			if _, err := os.Stat(preUpdateBackupPath(in.data, tc.running)); (err == nil) != tc.backup {
				t.Errorf("backup written = %v, want %v", err == nil, tc.backup)
			}
			if _, ok, _ := selfupdate.ReadState(updateMarker(in.data)); ok != tc.marker {
				t.Errorf("the marker left = %v, want %v", ok, tc.marker)
			}
			if !slices.Equal(in.restarts, tc.restarts) {
				t.Errorf("restarts (now flags) = %v, want %v", in.restarts, tc.restarts)
			}
			if tc.untouched {
				if slices.ContainsFunc(f.paths, func(p string) bool { return strings.HasPrefix(p, "/assets/") }) {
					t.Errorf("requests %v: something was fetched", f.paths)
				}
				if _, err := os.Stat(filepath.Join(filepath.Dir(in.exe), ".tenant-update")); err == nil {
					t.Error("a staging folder was made")
				}
			}
			if tc.path != "" && !slices.Contains(f.paths, tc.path) {
				t.Errorf("requests %v, want %s among them", f.paths, tc.path)
			}
			if tc.auth != "" && !slices.Contains(f.auth, tc.auth) {
				t.Errorf("authorization headers %q, want %q among them", f.auth, tc.auth)
			}
		})
	}
}

func TestUpdateInterruptedMarker(t *testing.T) {
	releaseBuild(t, "9.9.9")
	f := newFakeRelease(t, "v9.9.9", nil)
	in := newInstall(t)
	ctx := context.Background()
	marker := updateMarker(in.data)
	write := func(to string) {
		t.Helper()
		if err := selfupdate.WriteState(marker, selfupdate.State{From: "1.0.0", To: to, Step: "swap", Started: time.Now()}); err != nil {
			t.Fatal(err)
		}
	}

	write("9.9.9")
	if err := runUpdate(ctx, in.env(f, ""), updateOpts{check: true}); err != nil {
		t.Fatalf("finished update: %v", err)
	}
	if _, ok, _ := selfupdate.ReadState(marker); ok || !strings.Contains(in.out.String(), "update to 9.9.9 finished") {
		t.Errorf("marker kept = %v, stdout:\n%s", ok, in.out.String())
	}

	write("8.8.8")
	err := runUpdate(ctx, in.env(f, ""), updateOpts{check: true})
	if exitCodeOf(err) != 2 || !strings.Contains(err.Error(), "--rollback") {
		t.Errorf("another version's marker: exit %d, %v; want 2 and the rollback offer", exitCodeOf(err), err)
	}
	if _, ok, _ := selfupdate.ReadState(marker); !ok {
		t.Error("the marker must stay until the operator decides")
	}

	rec := eventtest.Capture(t)
	reportInterruptedUpdate(ctx, in.data)
	reportInterruptedUpdate(ctx, filepath.Join(in.data, "none"))
	watching := filepath.Join(in.data, "watching")
	if err := os.MkdirAll(watching, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := selfupdate.WriteState(updateMarker(watching), selfupdate.State{From: "1.0.0", To: "9.9.9", Step: "confirm", Started: time.Now()}); err != nil {
		t.Fatal(err)
	}
	reportInterruptedUpdate(ctx, watching)
	want := "The update from 1.0.0 to 8.8.8 was interrupted at swap; running 9.9.9"
	if ev := rec.Events(); len(ev) != 1 || ev[0].ID != catalog.UpdateInterrupted.Spec().ID || ev[0].Msg != want {
		t.Errorf("boot events = %v, want one UpdateInterrupted %q", ev, want)
	}

	if r := checkUpdate(ctx, &doctorEnv{c: &commonFlags{dataDir: in.data}}); r.Status != statusWarn || !strings.Contains(r.Detail, "interrupted at swap; running 9.9.9") {
		t.Errorf("doctor = %+v, want WARN with the marker's text", r)
	}

	if err := os.WriteFile(selfupdate.PrevPath(in.exe), []byte("previous"), 0o755); err != nil {
		t.Fatal(err)
	}
	in.out.Reset()
	if err := runUpdate(ctx, in.env(f, ""), updateOpts{rollback: true}); err != nil {
		t.Fatalf("--rollback: %v", err)
	}
	if b, _ := os.ReadFile(in.exe); string(b) != "previous" {
		t.Errorf("binary after rollback = %q", b)
	}
	if _, ok, _ := selfupdate.ReadState(marker); ok || !slices.Equal(in.restarts, []bool{false}) || !strings.Contains(in.out.String(), "tenant backup restore") {
		t.Errorf("after rollback: marker kept = %v, restarts %v, stdout:\n%s", ok, in.restarts, in.out.String())
	}
}

func TestServeUpdateCheck(t *testing.T) {
	releaseBuild(t, "1.0.0")
	f := newFakeRelease(t, "v9.9.9", nil)
	rec := eventtest.Capture(t)
	ctx := context.Background()
	available := func() int {
		n := 0
		for _, e := range rec.Events() {
			if e.Provider == "system" && e.ID == catalog.UpdateAvailable.Spec().ID {
				n++
			}
		}
		return n
	}

	announced := ""
	updateCheck(ctx, nil, f.srv.Client(), f.srv.URL, &announced)
	updateCheck(ctx, nil, f.srv.Client(), f.srv.URL, &announced)
	if n := available(); n != 1 || announced != "v9.9.9" {
		t.Errorf("a newer tag, twice: %d events, announced %q", n, announced)
	}

	version.Version, announced = "9.9.9", ""
	updateCheck(ctx, nil, f.srv.Client(), f.srv.URL, &announced)
	if n := available(); n != 1 {
		t.Errorf("the running version: %d events, want still 1", n)
	}

	version.Version = "1.0.0"
	off := false
	before := len(f.paths)
	updateCheck(ctx, &launchConfig{UpdateCheck: &off}, f.srv.Client(), f.srv.URL, &announced)
	if len(f.paths) != before || available() != 1 {
		t.Errorf("opted out: %d requests, %d events", len(f.paths)-before, available())
	}

	gone := httptest.NewServer(http.NotFoundHandler())
	gone.Close()
	updateCheck(ctx, nil, gone.Client(), gone.URL, &announced)
	if n := available(); n != 1 {
		t.Errorf("a connection error: %d events, want still 1", n)
	}

	version.Version, announced = "10.0.0", ""
	updateCheck(ctx, nil, f.srv.Client(), f.srv.URL, &announced)
	if n := available(); n != 1 || announced != "" {
		t.Errorf("ahead of the latest release: %d events, announced %q; want still 1 and nothing", n, announced)
	}
	version.Version = "9.9.9-rc.1"
	updateCheck(ctx, nil, f.srv.Client(), f.srv.URL, &announced)
	if n := available(); n != 2 || announced != "v9.9.9" || f.paths[len(f.paths)-1] != "/repos/o/r/releases" {
		t.Errorf("on a release candidate: %d events, announced %q, asked %s; want 2, v9.9.9, the list", n, announced, f.paths[len(f.paths)-1])
	}
}

func TestNewerThanRunning(t *testing.T) {
	releaseBuild(t, "0.3.0-rc.3")
	for tag, want := range map[string]bool{"v0.2.0": false, "v0.3.0-rc.2": false, "v0.3.0-rc.3": false, "v0.3.0-rc.4": true, "v0.3.0-rc.10": true,
		"v0.3.0": true, "v0.3.1-rc.1": true, "nightly": true} {
		if got := newerThanRunning(tag); got != want {
			t.Errorf("running 0.3.0-rc.3, release %s: newer = %v, want %v", tag, got, want)
		}
	}
	version.Version = "0.3.0-rc.3+own"
	if newerThanRunning("v0.3.0-rc.3") || !newerThanRunning("v0.3.0") {
		t.Error("a build of one's own of rc.3: rc.3 is not newer, and the release is")
	}
}

func TestUpdateLive(t *testing.T) {
	repo, token := os.Getenv("TENANT_UPDATE_REPO"), os.Getenv("GITHUB_TOKEN")
	if os.Getenv("TENANT_LIVE_UPDATE") != "1" || repo == "" || token == "" {
		t.Skip("TENANT_LIVE_UPDATE=1 with GITHUB_TOKEN and TENANT_UPDATE_REPO runs this against the real releases")
	}
	ctx := context.Background()
	rel, err := selfupdate.Latest(ctx, nil, "", repo, token)
	if err != nil {
		t.Fatal(err)
	}
	v := selfupdate.VersionOf(rel.Tag)
	dir := t.TempDir()
	asset := selfupdate.AssetName(v, runtime.GOOS, runtime.GOARCH)
	for _, name := range []string{asset, "checksums.txt"} {
		url, ok := rel.Assets[name]
		if !ok {
			t.Fatalf("release %s has no %s", rel.Tag, name)
		}
		if err := selfupdate.Download(ctx, nil, url, token, filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := checkRelease(dir, asset, rel.Tag, false); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(dir, exeName())
	if err := selfupdate.ExtractBinary(filepath.Join(dir, asset), bin, exeName()); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(bin, "version").CombinedOutput()
	if err != nil || !strings.Contains(string(out), v) {
		t.Fatalf("%s version: %v\n%s", rel.Tag, err, out)
	}
}

func TestUpdateAsksAboutTheNewBinarysProtection(t *testing.T) {
	noSigning(t)
	bin := buildFakeBin(t)
	archive := releaseArchive(t, bin)
	t.Setenv("TENANT_FAKE_VERSION", "9.9.9")
	prevPoll, prevHealth := updatePoll, updateHealth
	updatePoll, updateHealth = 5*time.Millisecond, 100*time.Millisecond
	t.Cleanup(func() { updatePoll, updateHealth = prevPoll, prevHealth })

	const off = `{"controls":[{"id":"linux.dumpable","name":"memory reads refused","ok":false,"reason":"operation not permitted","leaves":"another program can read Tenant's memory"},{"id":"linux.core-limit","name":"no core file","ok":true,"leaves":"a core file"}]}`
	const question = "Continue without it? [y/N]"
	for _, tc := range []struct {
		name       string
		report     string
		opts       updateOpts
		stdin      string
		noTerminal bool
		acked      string
		code       int
		errText    []string
		out        []string
		quiet      bool
		swapped    bool
		recorded   []string
	}{
		{name: "asked, and --yes is not the answer", report: off, opts: updateOpts{yes: true}, stdin: "y\n",
			out:     []string{"Tenant 9.9.9 could not apply", "memory reads refused (linux.dumpable)", "operation not permitted", "another program can read Tenant's memory", question, "updated 1.0.0 -> 9.9.9"},
			swapped: true, recorded: []string{"9.9.9"}},
		{name: "both questions at one terminal", report: off, stdin: "y\ny\n",
			out: []string{question, "Update 1.0.0 -> 9.9.9?", "updated 1.0.0 -> 9.9.9"}, swapped: true, recorded: []string{"9.9.9"}},
		{name: "yes to the protection, no to the update", report: off, stdin: "y\n\n", code: 2, errText: []string{"not confirmed"},
			out: []string{question}, recorded: []string{"9.9.9"}},
		{name: "no", report: off, opts: updateOpts{yes: true}, stdin: "n\n", code: 2,
			errText: []string{"not updated", "1.0.0 keeps running", "not acknowledged"}, out: []string{question}},
		{name: "unattended", report: off, opts: updateOpts{yes: true}, noTerminal: true, code: 2, quiet: true,
			errText: []string{"not updated", "1.0.0 keeps running", "9.9.9 cannot apply a process protection", "no terminal", "linux.dumpable", "operation not permitted", "another program can read Tenant's memory", "`tenant update` at a terminal"}},
		{name: "unattended, acknowledged for the new version", report: off, opts: updateOpts{yes: true}, noTerminal: true, acked: "9.9.9",
			quiet: true, out: []string{"updated 1.0.0 -> 9.9.9"}, swapped: true, recorded: []string{"9.9.9"}},
		{name: "unattended, acknowledged for the running version only", report: off, opts: updateOpts{yes: true}, noTerminal: true, acked: "1.0.0",
			code: 2, quiet: true, errText: []string{"1.0.0 keeps running"}, recorded: []string{"1.0.0"}},
		{name: "every control on", report: `{"controls":[{"id":"linux.dumpable","ok":true}]}`, opts: updateOpts{yes: true}, noTerminal: true,
			quiet: true, swapped: true},
		{name: "a debugattach build", report: `{"disabled":true,"controls":null}`, opts: updateOpts{yes: true}, noTerminal: true,
			quiet: true, swapped: true},
		{name: "a binary from before process protection", opts: updateOpts{yes: true}, noTerminal: true, quiet: true, swapped: true},
		{name: "a report that cannot be read", report: `{"controls":[{"id":`, opts: updateOpts{yes: true}, stdin: "y\n", code: 2, quiet: true,
			errText: []string{"not updated", "1.0.0 keeps running", "could not be read"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			releaseBuild(t, "1.0.0")
			t.Setenv("TENANT_FAKE_PROTECTION", tc.report)
			f := newFakeRelease(t, "v9.9.9", archive)
			f.hubVersion = "9.9.9"
			in := newInstall(t)
			u := in.env(f, tc.stdin)
			u.c.agent = "main"
			if tc.noTerminal {
				null, err := os.Open(os.DevNull)
				if err != nil {
					t.Fatal(err)
				}
				defer null.Close()
				u.stdin = null
			}
			if tc.acked != "" {
				stg, _ := loadSettings(in.cfg, "main")
				stg.Acknowledge("linux.dumpable", "operation not permitted", tc.acked, time.Now())
				if err := stg.Save(in.cfg, "main"); err != nil {
					t.Fatal(err)
				}
			}
			err := runUpdate(context.Background(), u, tc.opts)
			if exitCodeOf(err) != tc.code {
				t.Fatalf("exit %d (%v), want %d\n%s", exitCodeOf(err), err, tc.code, in.out.String())
			}
			for _, want := range tc.errText {
				if err == nil || !strings.Contains(err.Error(), want) {
					t.Errorf("err = %v, want it to say %q", err, want)
				}
			}
			for _, want := range tc.out {
				if !strings.Contains(in.out.String(), want) {
					t.Errorf("stdout lacks %q:\n%s", want, in.out.String())
				}
			}
			if tc.quiet && strings.Contains(in.out.String(), question) {
				t.Errorf("asked, with nobody to ask or nothing to ask about:\n%s", in.out.String())
			}
			got, rerr := os.ReadFile(in.exe)
			if rerr != nil {
				t.Fatalf("the binary must exist at every outcome: %v", rerr)
			}
			if swapped := bytes.Equal(got, bin); swapped != tc.swapped {
				t.Errorf("binary swapped = %v, want %v", swapped, tc.swapped)
			}
			if !tc.swapped {
				if string(got) != "old binary" || len(in.restarts) != 0 {
					t.Errorf("a refused update touched the install: binary %q, restarts %v", got[:min(len(got), 16)], in.restarts)
				}
				if _, err := os.Stat(preUpdateBackupPath(in.data, "1.0.0")); err == nil {
					t.Error("a refused update wrote the backup")
				}
			}
			var versions []string
			for _, a := range savedAcks(t, in.cfg) {
				if a.Control != "linux.dumpable" || a.Reason != "operation not permitted" {
					t.Errorf("recorded %+v", a)
				}
				versions = append(versions, a.Version)
			}
			if !slices.Equal(versions, tc.recorded) {
				t.Errorf("acknowledged for %v, want %v", versions, tc.recorded)
			}
		})
	}
}
