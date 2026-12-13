package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"tenant/internal/selfupdate"
)

// Where no service manager runs Tenant, an update asks the running serve to
// start again by itself (serverestart.go). When one takes the request the
// update goes on to its confirmation, and a version that does not come up is
// rolled back and the serve asked again. When none takes it, the operator is
// told what to restart, as before.
func TestUpdateAsksServeToStartAgain(t *testing.T) {
	noSigning(t)
	bin := buildFakeBin(t)
	archive := releaseArchive(t, bin)
	t.Setenv("TENANT_FAKE_VERSION", "9.9.9")
	prevPoll, prevHealth := updatePoll, updateHealth
	updatePoll, updateHealth = 5*time.Millisecond, 100*time.Millisecond
	wasRunning, wasStarters := runningTenant, startersOf
	t.Cleanup(func() {
		updatePoll, updateHealth = prevPoll, prevHealth
		runningTenant, startersOf = wasRunning, wasStarters
	})
	runningTenant = func(string) []string { return []string{"pid 4312"} }
	startersOf = func(context.Context, string) []string { return nil }

	for _, tc := range []struct {
		name    string
		hub     string // what /api/status reports after the restart
		takes   []bool // whether a serve takes each request, in order
		askErr  error
		code    int
		out     string
		errText string
		swapped bool
		asked   []bool // the now flag of each request made
		marker  bool   // the update's marker is left
	}{
		{name: "a serve takes the request and comes up on the new version", hub: "9.9.9", takes: []bool{true},
			out: "updated 1.0.0 -> 9.9.9", swapped: true, asked: []bool{false}},
		{name: "no serve takes the request: the operator restarts", hub: "1.0.0", takes: []bool{false},
			out: "updated 1.0.0 -> 9.9.9; restart Tenant to finish the update. Still running 1.0.0:\n  pid 4312", swapped: true, asked: []bool{false}},
		{name: "the new version does not come up: the old binary is back and serve is asked again", hub: "1.0.0", takes: []bool{true, true},
			code: 1, errText: "rolled the binary back; if the new version migrated data", asked: []bool{false, true}},
		{name: "and nothing takes the second request", hub: "1.0.0", takes: []bool{true, false},
			code: 1, errText: "rolled the binary back (restart failed: nothing took the request to start again)", asked: []bool{false, true}},
		// A request that cannot be made is a restart that failed: the
		// previous binary goes back (TEN-636), and serve runs on as it was.
		{name: "the request cannot be made", hub: "9.9.9", askErr: errors.New("the data folder is read-only"),
			code: 1, errText: "the data folder is read-only; Tenant was not restarted on 9.9.9, so the previous binary was put back: 1.0.0 is what runs, or starts next", asked: []bool{false}},
		// Interrupted just after serve took the request: serve starts again
		// on the new binary, so it is not taken back from under it; the
		// update says that nothing confirmed it, and its marker stays.
		{name: "interrupted after serve took the request", hub: "9.9.9", takes: []bool{true}, askErr: context.Canceled,
			code: 1, errText: "context canceled after serve took the request to start again on 9.9.9: nothing confirmed that it came up; `tenant update --rollback` puts 1.0.0 back",
			swapped: true, asked: []bool{false}, marker: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			releaseBuild(t, "1.0.0")
			f := newFakeRelease(t, "v9.9.9", archive)
			f.hubVersion = tc.hub
			in := newInstall(t)
			u := in.env(f, "")
			u.restart = nil
			var asked []bool
			u.ask = func(_ context.Context, now bool) (bool, error) {
				asked = append(asked, now)
				if tc.askErr != nil {
					return len(tc.takes) > 0 && tc.takes[0], tc.askErr
				}
				return tc.takes[len(asked)-1], nil
			}
			err := runUpdate(context.Background(), u, updateOpts{yes: true})
			if exitCodeOf(err) != tc.code {
				t.Fatalf("exit %d (%v), want %d\n%s", exitCodeOf(err), err, tc.code, in.out.String())
			}
			if tc.errText != "" && (err == nil || !strings.Contains(err.Error(), tc.errText)) {
				t.Errorf("err = %v, want it to say %q", err, tc.errText)
			}
			if !strings.Contains(in.out.String(), tc.out) {
				t.Errorf("stdout:\n%s\nwant %q", in.out.String(), tc.out)
			}
			if !slices.Equal(asked, tc.asked) {
				t.Errorf("requests (their now flags) = %v, want %v", asked, tc.asked)
			}
			got, err := os.ReadFile(in.exe)
			if err != nil {
				t.Fatalf("the binary must exist at every outcome: %v", err)
			}
			if swapped := bytes.Equal(got, bin); swapped != tc.swapped {
				t.Errorf("binary swapped = %v, want %v", swapped, tc.swapped)
			}
			if _, ok, _ := selfupdate.ReadState(updateMarker(in.data)); ok != tc.marker {
				t.Errorf("the update's marker left = %v, want %v", ok, tc.marker)
			}
			if len(in.restarts) != 0 {
				t.Errorf("the service manager was asked to restart %v: no service is installed here", in.restarts)
			}
		})
	}
}
