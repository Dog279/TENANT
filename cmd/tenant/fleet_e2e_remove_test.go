package main

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

// Removing a machine on real processes: a master and two machines. One joins
// a group as it enrolls and is removed while its link is up; the other is
// removed while it is off, and is told when it next starts. Each child then
// deletes everything of its own and ends, and the master forgets it.
func TestFleetRemoveEndToEnd(t *testing.T) {
	if testing.Short() {
		t.Skip("starts a master and two machines as processes")
	}
	h := thisHost(t)
	m := h.master(false)
	m.serve()
	m.init("")

	// A group, and a machine that joins it with its code: nothing is typed
	// about the group after `fleet enroll --group`.
	from := m.proc.out.count()
	m.must(nil, "fleet", "group", "create", "web")
	m.schemes(from) // the running master has read the group the command line made
	web1 := e2eEnrollInto(t, m, h, "web1", "web")
	if out := m.must(nil, "fleet", "group", "show", "web"); !strings.Contains(out, "web1") {
		t.Fatalf("web1 enrolled with --group web and is not in the group:\n%s", out)
	}
	web1.run()
	web1.state("connected to the master")
	e2eChildFiles(t, web1, true)

	// Removed while online: its child is told within seconds, wipes itself
	// and ends by itself; the master's record goes once it was told.
	from = m.proc.out.count()
	if out := m.must(nil, "fleet", "remove", "web1", "--yes"); !strings.Contains(out, "removed web1") {
		t.Fatalf("fleet remove:\n%s", out)
	}
	web1.proc.ended("the removed machine's child ends by itself")
	if !strings.Contains(web1.proc.said(), "removed this machine from the fleet") {
		t.Errorf("the child did not say why it ended:\n%s", web1.proc.said())
	}
	e2eChildFiles(t, web1, false)
	m.proc.await(from, "was told to wipe itself", "serve says the removed machine was told")
	if out := m.must(nil, "fleet", "list"); strings.Contains(out, "web1") {
		t.Errorf("a removed machine that was told is still listed:\n%s", out)
	}
	if out := m.must(nil, "fleet", "group", "show", "web"); strings.Contains(out, "web1") {
		t.Errorf("a removed machine is still in its group:\n%s", out)
	}
	// It is no child any more: enrolling it again is a fresh install's.
	if out, exit := web1.tenant("status"); exit == 0 && strings.Contains(out, "connected") {
		t.Errorf("a wiped machine still has a child: %s", out)
	}

	// Removed while off: listed as removed until its child next dials.
	web2 := m.joinByCode(h, "web2")
	e2eChildFiles(t, web2, true)
	m.must(nil, "fleet", "remove", "web2", "--yes")
	if out := m.must(nil, "fleet", "list"); !regexp.MustCompile(`web2\s+removed`).MatchString(out) {
		t.Errorf("a machine removed while off is not listed as removed:\n%s", out)
	}
	// Nothing reaches it meanwhile: it is revoked.
	if out, _, exit := m.cli(nil, "fleet", "pause", "web2"); exit == 0 {
		t.Errorf("a removed machine was paused: %s", out)
	}
	from = m.proc.out.count()
	web2.run()
	web2.proc.ended("the machine removed while off wipes itself when it starts")
	e2eChildFiles(t, web2, false)
	m.proc.await(from, "was told to wipe itself", "serve says the second machine was told")
	if out := m.must(nil, "fleet", "list"); strings.Contains(out, "web2") {
		t.Errorf("the second removed machine is still listed:\n%s", out)
	}
}

// e2eEnrollInto is joinByCode for a machine that joins groups as it enrolls.
func e2eEnrollInto(t *testing.T, m *e2eMaster, h *e2eHost, name string, groups ...string) *e2eChild {
	t.Helper()
	c := &e2eChild{t: t, host: h, m: m, name: name, dir: h.join(name, "child"), scratch: h.join(name)}
	if err := os.MkdirAll(c.scratch, 0o700); err != nil {
		t.Fatal(err)
	}
	args := []string{"fleet", "enroll", name}
	for _, g := range groups {
		args = append(args, "--group", g)
	}
	code, errOut, exit := m.cli(nil, args...)
	if code = strings.TrimSpace(code); exit != 0 || !strings.HasPrefix(code, "tntfleet2_") {
		t.Fatalf("%s: exit %d, standard output %q\n%s", strings.Join(args, " "), exit, code, errOut)
	}
	if !strings.Contains(errOut, "joins group(s) "+strings.Join(groups, ", ")) {
		t.Errorf("fleet enroll --group does not say which groups the machine joins:\n%s", errOut)
	}
	out, errOut, exit := h.run(e2eSpec{Argv: []string{"child", "install", "--dir", c.dir}, Env: map[string]string{childCodeEnv: code}, Scratch: c.scratch})
	enrolled := e2eEnrolled.FindStringSubmatch(out)
	if exit != 0 || enrolled == nil {
		t.Fatalf("child install for %s: exit %d\n%s\n%s", name, exit, out, errOut)
	}
	c.id = enrolled[2]
	return c
}

// e2eChildFiles checks that everything a child keeps on its machine is there,
// or that all of it is gone: its directory, its working files and its unit.
func e2eChildFiles(t *testing.T, c *e2eChild, there bool) {
	t.Helper()
	units, _ := filepath.Glob(filepath.Join(c.scratch, "units", "*", "*"))
	deadline := time.Now().Add(10 * time.Second) // the unit goes as the process ends
	for !there && len(units) > 0 && time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
		units, _ = filepath.Glob(filepath.Join(c.scratch, "units", "*", "*"))
	}
	for _, p := range []string{c.dir, childDataDir(c.dir)} {
		if _, err := os.Lstat(p); (err == nil) != there {
			t.Errorf("%s: there=%v, want %v (%v)", p, err == nil, there, err)
		}
	}
	if (len(units) > 0) != there && (there || len(units) > 0) {
		// Windows keeps a child's task in the scheduler, not in a file: there
		// the service manager's log is the record (below).
		if _, err := os.Lstat(filepath.Join(c.scratch, "units")); err == nil {
			t.Errorf("%s's unit files: %v, want there=%v", c.name, units, there)
		}
	}
	if !there {
		if log, _ := os.ReadFile(filepath.Join(c.scratch, "service-manager.log")); len(log) == 0 {
			t.Errorf("%s asked the service manager nothing about its own service", c.name)
		}
	}
}
