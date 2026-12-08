package sandbox

import (
	"slices"
	"testing"
	"time"
)

// noZone makes the machine's zone z for one test ("" for none).
func noZone(t *testing.T, z string) {
	t.Helper()
	prev := hostZone
	hostZone = func() string { return z }
	t.Cleanup(func() { hostZone = prev })
}

// The docker CLI is given the machine's zone as TZ when the machine has no
// TZ of its own, so a profile that forwards TZ carries it into the container:
// a job's output said 00:47 where Tenant's own list of jobs said 16:47.
func TestCliEnvCarriesTheMachinesZone(t *testing.T) {
	noZone(t, "Europe/Paris")
	if got, want := cliEnv([]string{"PATH=/bin"}), []string{"PATH=/bin", "TZ=Europe/Paris"}; !slices.Equal(got, want) {
		t.Errorf("no TZ set: %v, want %v", got, want)
	}
	// The operator's own TZ is kept, whatever it says.
	for _, own := range []string{"TZ=UTC", "TZ="} {
		if got, want := cliEnv([]string{own, "PATH=/bin"}), []string{own, "PATH=/bin"}; !slices.Equal(got, want) {
			t.Errorf("%q set: %v, want %v", own, got, want)
		}
	}
	noZone(t, "")
	if got, want := cliEnv([]string{"PATH=/bin"}), []string{"PATH=/bin"}; !slices.Equal(got, want) {
		t.Errorf("a machine that does not name its zone: %v, want %v", got, want)
	}
}

func TestValidZone(t *testing.T) {
	for _, z := range []string{"UTC", "Europe/Paris", "America/Argentina/Buenos_Aires", "Etc/GMT+8", "Etc/GMT-14"} {
		if !validZone(z) {
			t.Errorf("%q refused", z)
		}
	}
	for _, z := range []string{"", "Etc/Unknown", "/etc/passwd", "Europe/", "Europe//Paris", "Europe/Paris\n", "a b", "x=y", "Pacific Standard Time",
		"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"} {
		if validZone(z) {
			t.Errorf("%q taken for a zone name", z)
		}
	}
}

// What this machine says its zone is, when it says anything, is a zone the
// database knows, and it is the zone the clock here runs on.
func TestSystemZoneIsThisMachinesZone(t *testing.T) {
	z := systemZone()
	if z == "" {
		t.Skip("this system does not name its zone")
	}
	if !validZone(z) {
		t.Fatalf("the system's zone %q does not read as a zone name", z)
	}
	loc, err := time.LoadLocation(z)
	if err != nil {
		t.Skipf("no zone database here to check %q against: %v", z, err)
	}
	now := time.Now()
	_, here := now.Zone()
	if _, there := now.In(loc).Zone(); there != here {
		t.Errorf("the system's zone %q is %d s from UTC; the clock here is %d s", z, there, here)
	}
}
