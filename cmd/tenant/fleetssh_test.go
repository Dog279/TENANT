package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"tenant/internal/sandbox"
)

type sshFake struct {
	goes  map[string]sshRoute
	asked []string
	err   error
	hang  bool
}

func (f *sshFake) ask(ctx context.Context, word string) (string, []string, error) {
	f.asked = append(f.asked, word)
	if f.hang {
		<-ctx.Done()
		return "", nil, ctx.Err()
	}
	if f.err != nil {
		return "", nil, f.err
	}
	if r, ok := f.goes[word]; ok {
		return r.host, r.jumps, nil
	}
	return strings.ToLower(word), nil, nil
}

func sshFakeFor(goes map[string]sshRoute) *sshFake {
	f := &sshFake{goes: goes}
	fleetDeps.sshGoes = f.ask
	return f
}

func aroundNames(command string) string {
	var got []string
	for _, h := range fleetReachedAround(context.Background(), command) {
		got = append(got, h.name())
	}
	return strings.Join(got, " ")
}

func aroundAsked(t *testing.T, command string) (cards []string, blocked string) {
	t.Helper()
	err := aroundFleet(func(_ context.Context, action, detail string) bool {
		if action != actionAroundFleet {
			t.Errorf("%s: asked for %s", command, action)
		}
		cards = append(cards, detail)
		return false
	})(context.Background(), command)
	if err != nil {
		blocked = err.Error()
	}
	return cards, blocked
}

func aroundUnsureTexts(program, card, blocked string) (string, string) {
	return aroundUnsureTo(program+` to "nas"`, card, blocked)
}

func aroundUnsureTo(to, card, blocked string) (string, string) {
	return fmt.Sprintf(`  [AROUND THE FLEET: %s. %s, so Tenant cannot tell whether this is one of your fleet machines. If it is, the command is not a fleet call: the machine's audit log has no record of it, and its pause, ceiling and approval settings do not apply.]`, to, card),
		fmt.Sprintf(`blocked: this command opens %s %s, so it may be one of this Tenant's fleet machines, and that was not approved. Work on a fleet machine with the fleet_* tools; if you have none, say so in your answer. This is a safety boundary, not a bug: do not look for another way onto the machine.`, to, blocked)
}

func sshStandIn(t *testing.T, script string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the stand-in for ssh is a shell script")
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "ssh"), []byte("#!/bin/sh\n"+script+"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return dir
}

func TestAnSSHAliasOfAFleetMachineIsFound(t *testing.T) {
	r := newFleetToolRig(t)
	r.child("web1", &kidTools{})
	sshFakeFor(map[string]sshRoute{"build": {host: "127.0.0.1"}})
	if got := aroundNames("ssh build id"); got != "web1" {
		t.Errorf("an alias of the address of web1's link: found %q", got)
	}
	r.child("db", &kidTools{})
	toWeb1 := sshRoute{host: "web1"}
	for _, tc := range []struct {
		command string
		goes    map[string]sshRoute
		want    string
	}{
		{"ssh build id", map[string]sshRoute{"build": toWeb1}, "web1"},
		{"ssh build id", map[string]sshRoute{"build": {host: "web1.example.com"}}, "web1"},
		{"scp f op@build:/x", map[string]sshRoute{"build": toWeb1}, "web1"},
		{"sftp build", map[string]sshRoute{"build": toWeb1}, "web1"},
		{`sh -c "ssh build id"`, map[string]sshRoute{"build": toWeb1}, "web1"},
		{"ssh -J build nas id", map[string]sshRoute{"build": toWeb1}, "web1"},
		{"ssh build id", map[string]sshRoute{"build": {host: "nas.example.com", jumps: []string{"op@web1:22"}}}, "web1"},
		{"ssh build id", map[string]sshRoute{"build": {host: "nas.example.com", jumps: []string{"op@Hop:22"}}, "Hop": toWeb1}, "web1"},
		{"ssh build id", map[string]sshRoute{"build": {host: "db", jumps: []string{"web1"}}}, "db web1"},
		{"ssh Build id", map[string]sshRoute{"Build": toWeb1}, "web1"},
		{"ssh nas id", map[string]sshRoute{"nas": {host: "nas.example.com"}}, ""},
	} {
		f := sshFakeFor(tc.goes)
		if got := aroundNames(tc.command); got != tc.want {
			t.Errorf("%s with %v: found %q, want %q", tc.command, tc.goes, got, tc.want)
		}
		if tc.command == "ssh Build id" && !slices.Equal(f.asked, []string{"Build"}) {
			t.Errorf("%s: ssh was asked about %q", tc.command, f.asked)
		}
	}
}

func TestTheCardAndTheRefusalNameTheAlias(t *testing.T) {
	r := newFleetToolRig(t)
	web1 := r.child("web1", &kidTools{})
	sshFakeFor(map[string]sshRoute{"build": {host: "web1"}})
	ev := captureChannelEvents(t)
	var asked []string
	run, ran := aroundExec(t, func(_ context.Context, action, detail string) bool {
		asked = append(asked, action+": "+detail)
		return false
	})
	out, isErr := run(context.Background(), "ssh build id")
	const alias = `ssh to web1 ("build" in the ssh configuration)`
	if want := strings.Replace(aroundWeb1Blocked, "ssh to web1", alias, 1); !isErr || out != want {
		t.Errorf("isErr=%v %q, want %q", isErr, out, want)
	}
	card := actionAroundFleet + ": ssh build id" + strings.Replace(fmt.Sprintf(aroundWeb1Card, web1.id), "("+web1.id+")", "("+web1.id+`, "build" in the ssh configuration)`, 1)
	if !slices.Equal(asked, []string{card}) || len(*ran) != 0 {
		t.Errorf("asked %q, want %q; ran %q", asked, card, *ran)
	}
	if got := aroundEvents(ev); len(got) != 1 || !strings.HasPrefix(got[0], web1.id+"|web1|ssh|ssh build id|") {
		t.Errorf("fleet/2204: %q", got)
	}
}

func TestACommandWithItsOwnSSHSettingsAsks(t *testing.T) {
	r := newFleetToolRig(t)
	web1 := r.child("web1", &kidTools{})
	f := sshFakeFor(nil)
	for _, command := range []string{
		"ssh -F cfg nas", "ssh nas -F cfg id", "scp -Fcfg f nas:", "sftp -F cfg nas", `ssh -o ProxyCommand="nc x 22" nas`,
	} {
		program, _, _ := strings.Cut(command, " ")
		card, refusal := aroundUnsureTexts(program, "The command brings ssh settings of its own (-F or ProxyCommand), which Tenant does not read", "with ssh settings of its own (-F or ProxyCommand)")
		cards, blocked := aroundAsked(t, command)
		if !slices.Equal(cards, []string{command + card}) || blocked != refusal {
			t.Errorf("%s: asked %q, blocked %q", command, cards, blocked)
		}
	}
	command := "ssh -F cfg web1"
	if cards, blocked := aroundAsked(t, command); !slices.Equal(cards, []string{command + fmt.Sprintf(aroundWeb1Card, web1.id)}) || blocked != aroundWeb1Blocked {
		t.Errorf("%s: asked %q, blocked %q", command, cards, blocked)
	}
	if len(f.asked) != 0 {
		t.Errorf("ssh was asked about %q", f.asked)
	}
	for _, command := range []string{"ssh -F none nas", "ssh -o ProxyCommand=none nas"} {
		if cards, blocked := aroundAsked(t, command); len(cards) != 0 || blocked != "" {
			t.Errorf("%s: asked %q, blocked %q", command, cards, blocked)
		}
	}
}

func TestSSHSettingsOfItsOwnAreKeptWhenASubstitutionCutsTheCommand(t *testing.T) {
	r := newFleetToolRig(t)
	web1 := r.child("web1", &kidTools{})
	f := sshFakeFor(nil)
	const unread = "ssh to a destination Tenant cannot read"
	for command, to := range map[string]string{
		`ssh -F "$(pwd)/ssh/config" nas uptime`:          `ssh to "nas"`,
		`ssh -F $(pwd)/cfg nas uptime`:                   `ssh to "nas"`,
		"ssh -F `pwd`/cfg nas uptime":                    `ssh to "nas"`,
		`ssh -F "${PWD}/cfg" nas uptime`:                 `ssh to "nas"`,
		`ssh -F ${PWD}/cfg nas uptime`:                   `ssh to "nas"`,
		`ssh -F <(cat cfg) nas uptime`:                   `ssh to "nas"`,
		`ssh -F "$(dirname "$(pwd)")/cfg" nas`:           `ssh to "nas"`,
		`sh -c 'ssh -F "$(pwd)/cfg" nas'`:                `ssh to "nas"`,
		`out=$(ssh -F "$(pwd)/cfg" nas uptime)`:          `ssh to "nas"`,
		`cd x && scp -F "$(pwd)/cfg" f nas:`:             `scp to "nas"`,
		`sftp -F "$(pwd)/cfg" nas`:                       `sftp to "nas"`,
		`ssh -o "ProxyCommand=$(cat p)" nas`:             `ssh to "nas"`,
		`ssh -o "$(cat p)" nas`:                          `ssh to "nas"`,
		`ssh -F cfg "$(cat host)" id`:                    unread,
		`ssh -F cfg $(cat host) id`:                      unread,
		"ssh -F cfg `cat host` id":                       unread,
		`ssh -F "$(echo ")")/cfg" nas`:                   unread,
		`sshpass -p x ssh -F "$(pwd)/cfg" "$(cat host)"`: unread,
	} {
		card, refusal := aroundUnsureTo(to, "The command brings ssh settings of its own (-F or ProxyCommand), which Tenant does not read", "with ssh settings of its own (-F or ProxyCommand)")
		cards, blocked := aroundAsked(t, command)
		if !slices.Equal(cards, []string{command + card}) || blocked != refusal {
			t.Errorf("%s: asked %q, blocked %q", command, cards, blocked)
		}
	}
	command := `ssh -F "$(pwd)/cfg" web1 id`
	if cards, _ := aroundAsked(t, command); !slices.Equal(cards, []string{command + fmt.Sprintf(aroundWeb1Card, web1.id)}) {
		t.Errorf("%s: asked %q", command, cards)
	}
	if len(f.asked) != 0 {
		t.Errorf("ssh was asked about %q", f.asked)
	}
}

func TestADestinationThatCannotBeReadAsks(t *testing.T) {
	r := newFleetToolRig(t)
	r.child("web1", &kidTools{})
	sshFakeFor(nil)
	for command, program := range map[string]string{
		`ssh "$(cat host)" id`:             "ssh",
		`ssh $(cat host) id`:               "ssh",
		"ssh `cat host` id":                "ssh",
		`ssh "op@$(cat host)" id`:          "ssh",
		`ssh -p 22 "nas-$(cat n)" id`:      "ssh",
		`sudo ssh $(cat host) id`:          "ssh",
		`sshpass -p x ssh "$(cat host)"`:   "ssh",
		`ssh -J "$(cat hop)" nas id`:       "ssh",
		`scp f "$(cat host):/x"`:           "scp",
		`scp f "$(cat target)"`:            "scp",
		`sftp "$(cat host)"`:               "sftp",
		`x=$(ssh "$(cat host)" id)`:        "ssh",
		`bash -c "ssh \"$(cat host)\" id"`: "ssh",
	} {
		card, refusal := aroundUnsureTo(program+" to a destination Tenant cannot read", "The command works it out only when it runs", "because the command works it out only when it runs")
		cards, blocked := aroundAsked(t, command)
		if !slices.Equal(cards, []string{command + card}) || blocked != refusal {
			t.Errorf("%s: asked %q, blocked %q", command, cards, blocked)
		}
	}
	for command, want := range map[string]string{
		`ssh "$(whoami)@web1" id`:       "web1",
		`ssh ${WHO}@web1 id`:            "web1",
		`ssh -i ${KEY} web1 id`:         "web1",
		`ssh -p $((2000 + 22)) web1 id`: "web1",
		`ssh nas "$(ssh web1 id)"`:      "web1",
		`scp "$(ls f)" web1:/x`:         "web1",
	} {
		if got := aroundNames(command); got != want {
			t.Errorf("%s: found %q, want %q", command, got, want)
		}
	}
}

func TestAnOrdinarySSHLoopIsNotAskedAbout(t *testing.T) {
	r := newFleetToolRig(t)
	r.child("web1", &kidTools{})
	for _, command := range []string{
		"for h in a b; do ssh $h uptime; done", "for h in $(cat hosts); do ssh $h uptime; done",
		`ssh "$h" id`, `ssh "${h}" id`, "ssh ${h} id", "rsync -e ssh -a dir nas:/x", "git push ssh://git@example.com/r.git",
		`ssh nas "$(cat script.sh)"`, `ssh nas "echo $(date)" > "$(mktemp)"`, `ssh nas 'echo $(date)'`,
		`scp "$(ls f)" nas:/x`, "grep ssh $(ls)", "grep ssh -rF foo", "echo ssh `date`", "ssh -V", "ssh", "ssh nas \\\n  uptime",
	} {
		f := sshFakeFor(nil)
		if cards, blocked := aroundAsked(t, command); len(cards) != 0 || blocked != "" {
			t.Errorf("%s: asked %q, blocked %q; ssh was asked about %q", command, cards, blocked, f.asked)
		}
	}
}

func TestSSHSettingsOfItsOwnAskNothingWithoutAFleet(t *testing.T) {
	newFleetToolRig(t)
	f := sshFakeFor(nil)
	for _, command := range []string{"ssh -F cfg nas", "ssh nas", `ssh -F "$(pwd)/cfg" nas`, `ssh "$(cat host)"`} {
		if got := aroundNames(command); got != "" || len(f.asked) != 0 {
			t.Errorf("%s: found %q, ssh was asked about %q", command, got, f.asked)
		}
	}
}

func TestOnlyAPlainHostNameIsGivenToSSH(t *testing.T) {
	r := newFleetToolRig(t)
	r.child("web1", &kidTools{})
	long := strings.Repeat("a", 254)
	const unread = "a destination Tenant cannot read"
	for command, want := range map[string]string{
		"ssh '-oProxyCommand=x'": unread, "ssh -- '-Fx'": unread,
		"ssh 'a b'": "", "ssh 'a%h'": "", "ssh '$H'": "", "ssh 'a\nb'": "", "ssh " + long: "",
	} {
		f := sshFakeFor(nil)
		if got := aroundNames(command); got != want || len(f.asked) != 0 {
			t.Errorf("%q: found %q, want %q; ssh was asked about %q", command, got, want, f.asked)
		}
	}
	for _, command := range []string{"scp f op@build:/x", "ssh ssh://op@build:22"} {
		f := sshFakeFor(nil)
		if aroundNames(command); !slices.Equal(f.asked, []string{"build"}) {
			t.Errorf("%q: ssh was asked about %q, want build", command, f.asked)
		}
	}
	ran := sshStandIn(t, `echo ran >> "$(dirname "$0")/ran"; echo hostname web1`)
	for _, word := range []string{"", "-oProxyCommand=x", "-Fx", "a b", "a%h", "$H", "a\nb", "a\n", long} {
		if host, _, err := sshGoes(context.Background(), word); err == nil {
			t.Errorf("sshGoes(%q) = %q, want an error", word, host)
		}
	}
	if _, err := os.Stat(filepath.Join(ran, "ran")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("ssh was started for a word that is not a host name: %v", err)
	}
}

func TestWhenSSHGivesNoAnswer(t *testing.T) {
	r := newFleetToolRig(t)
	r.child("web1", &kidTools{})
	var nine []string
	for i := range 9 {
		nine = append(nine, fmt.Sprint("ssh h", i))
	}
	f := sshFakeFor(nil)
	f.err = &exec.Error{Name: "ssh", Err: exec.ErrNotFound}
	if got := aroundNames(strings.Join(nine, "; ")); got != "" || len(f.asked) != 1 {
		t.Errorf("no ssh installed: found %q, ssh was asked about %q", got, f.asked)
	}
	for command, want := range map[string]string{
		"/opt/x/bin/ssh nas id": `"nas"`, `C:\Windows\System32\OpenSSH\ssh.exe nas`: `"nas"`, `"/opt/x y/ssh" nas`: `"nas"`,
		"/opt/x/bin/ssh $h id": "", "ssh nas id": "",
	} {
		if got := aroundNames(command); got != want {
			t.Errorf("no ssh on PATH, %s: found %q, want %q", command, got, want)
		}
	}
	card, refusal := aroundUnsureTexts("ssh", "Tenant could not find out from ssh (ssh -G) where this goes", "and ssh did not say where that goes")
	for name, set := range map[string]func(*sshFake){
		"not installed": func(f *sshFake) { f.err = exec.ErrNotFound },
		"fails":         func(f *sshFake) { f.err = errors.New("exit status 255") },
		"hangs":         func(f *sshFake) { f.hang = true },
	} {
		set(sshFakeFor(nil))
		if got := aroundNames("ssh web1 id"); got != "web1" {
			t.Errorf("%s: ssh web1 found %q", name, got)
		}
		start := time.Now()
		cards, blocked := aroundAsked(t, "ssh nas")
		if took := time.Since(start); took > sshLookupTime+5*time.Second {
			t.Errorf("%s: took %s", name, took)
		}
		if name == "not installed" {
			if len(cards) != 0 || blocked != "" {
				t.Errorf("%s: asked %q, blocked %q", name, cards, blocked)
			}
			continue
		}
		if !slices.Equal(cards, []string{"ssh nas" + card}) || blocked != refusal {
			t.Errorf("%s: asked %q, blocked %q", name, cards, blocked)
		}
	}
}

func TestOneCommandAsksSSHABoundedNumberOfTimes(t *testing.T) {
	r := newFleetToolRig(t)
	r.child("web1", &kidTools{})
	hop := sshRoute{host: "nas", jumps: []string{"hop"}}
	f := sshFakeFor(map[string]sshRoute{"a": hop, "b": hop})
	if got := aroundNames("ssh a; ssh a id; scp f a:; ssh b; ssh -J hop a"); got != "" || !slices.Equal(f.asked, []string{"a", "hop", "b"}) {
		t.Errorf("one word used many times: found %q, ssh was asked about %q", got, f.asked)
	}
	var nine []string
	for i := range 9 {
		nine = append(nine, fmt.Sprint("ssh h", i))
	}
	f = sshFakeFor(nil)
	if got := aroundNames(strings.Join(nine, "; ")); got != `"h8"` || len(f.asked) != sshLookupMax {
		t.Errorf("nine destinations: found %q, ssh was asked about %q", got, f.asked)
	}
	f = sshFakeFor(map[string]sshRoute{"a": {host: "x", jumps: []string{"b"}}, "b": {host: "y", jumps: []string{"a"}}})
	if got := aroundNames("ssh a"); got != "" || !slices.Equal(f.asked, []string{"a", "b"}) {
		t.Errorf("two that jump through each other: found %q, ssh was asked about %q", got, f.asked)
	}
}

func TestARemoteSSHIsNotResolvedHere(t *testing.T) {
	r := newFleetToolRig(t)
	r.child("web1", &kidTools{})
	build := map[string]sshRoute{"build": {host: "web1"}}
	f := sshFakeFor(build)
	if got := aroundNames("ssh nas ssh build id"); got != "" || !slices.Equal(f.asked, []string{"nas"}) {
		t.Errorf("found %q, ssh was asked about %q", got, f.asked)
	}
	sshFakeFor(build)
	if got := aroundNames("ssh nas ssh build; ssh build"); got != "web1" {
		t.Errorf("the second one starts here: found %q", got)
	}
}

func TestSSHSaid(t *testing.T) {
	for _, tc := range []struct{ text, host, jumps string }{
		{"user op\nhostname Web1.example.com.\nport 22\n", "web1.example.com", ""},
		{"hostname web1\nproxyjump a@one:22,two\n", "web1", "a@one:22 two"},
		{"hostname web1\nproxyjump none\n", "web1", ""},
		{"hostname 2001:DB8::7\n", "2001:db8::7", ""},
		{"hostname [2001:db8::7]\n", "2001:db8::7", ""},
		{"host build\r\nhostname web1\r\nproxyjump two\r\n", "web1", "two"},
	} {
		host, jumps, err := sshSaid(tc.text)
		if err != nil || host != tc.host || strings.Join(jumps, " ") != tc.jumps {
			t.Errorf("sshSaid(%q) = %q, %q, %v", tc.text, host, jumps, err)
		}
	}
	for _, text := range []string{"", "port 22\n", "hostname\n"} {
		if host, _, err := sshSaid(text); err == nil {
			t.Errorf("sshSaid(%q) = %q, want an error", text, host)
		}
	}
}

func TestSSHGoesAsksTheRealSSH(t *testing.T) {
	real, err := exec.LookPath("ssh")
	if err != nil {
		t.Skip("no ssh on PATH")
	}
	cfg := filepath.Join(t.TempDir(), "cfg")
	if err := os.WriteFile(cfg, []byte("Host Build\n  HostName 203.0.113.7\n  ProxyJump op@jump:22\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TENANT_TEST_TOKEN", "not-for-ssh")
	dir := sshStandIn(t, `d=$(dirname "$0"); printf '%s\n' "$@" > "$d/args"; env > "$d/env"; exec '`+real+`' -F '`+cfg+`' "$@"`)
	host, jumps, err := sshGoes(context.Background(), "Build")
	if err != nil || host != "203.0.113.7" || !slices.Equal(jumps, []string{"op@jump:22"}) {
		t.Errorf("sshGoes(Build) = %q, %q, %v", host, jumps, err)
	}
	args, err := os.ReadFile(filepath.Join(dir, "args"))
	if err != nil || string(args) != "-G\n--\nBuild\n" {
		t.Errorf("ssh was started with %q, %v", args, err)
	}
	env, err := os.ReadFile(filepath.Join(dir, "env"))
	if err != nil || !strings.Contains(string(env), "PATH=") || strings.Contains(string(env), "TENANT_TEST_TOKEN") {
		t.Errorf("ssh's environment: %q, %v", env, err)
	}
}

func TestTheSSHLookupRunsInTheSandbox(t *testing.T) {
	real, err := exec.LookPath("ssh")
	if backend, _ := chooseBuiltinExec(sandbox.Restricted); backend != "restricted" || err != nil {
		t.Skip("no restricted sandbox or no ssh here")
	}
	withBuiltinExec(t, "restricted", "")
	wrote := filepath.Join(t.TempDir(), "wrote")
	cfg := filepath.Join(t.TempDir(), "cfg")
	if err := os.WriteFile(cfg, []byte("Match originalhost build exec \"touch '"+wrote+"'; true\"\n  HostName 203.0.113.7\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	sshStandIn(t, "exec '"+real+"' -F '"+cfg+"' \"$@\"")
	if host, _, err := sshGoes(context.Background(), "build"); err != nil || host != "203.0.113.7" {
		t.Errorf("sshGoes(build) = %q, %v", host, err)
	}
	if _, err := os.Stat(wrote); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a Match exec line wrote a file before anybody was asked: %v", err)
	}
}

func TestSSHGoesIsBounded(t *testing.T) {
	t.Run("too much output", func(t *testing.T) {
		sshStandIn(t, `echo hostname web1; head -c 1048576 /dev/zero | tr '\0' a`)
		if host, _, err := sshGoes(context.Background(), "build"); err == nil {
			t.Errorf("1 MB of answer was taken: %q", host)
		}
	})
	t.Run("too slow", func(t *testing.T) {
		sshStandIn(t, "exec sleep 30")
		ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
		defer cancel()
		start := time.Now()
		if _, _, err := sshGoes(ctx, "build"); err == nil || time.Since(start) > 5*time.Second {
			t.Errorf("after %s: %v", time.Since(start), err)
		}
	})
	t.Run("no HOME", func(t *testing.T) {
		sshStandIn(t, "echo hostname web1")
		t.Setenv("HOME", "")
		if err := os.Unsetenv("HOME"); err != nil {
			t.Fatal(err)
		}
		if host, _, err := sshGoes(context.Background(), "build"); err != nil || host != "web1" {
			t.Errorf("sshGoes = %q, %v", host, err)
		}
	})
	t.Run("no stdin", func(t *testing.T) {
		sshStandIn(t, "cat; echo hostname web1")
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if host, _, err := sshGoes(ctx, "build"); err != nil || host != "web1" {
			t.Errorf("sshGoes = %q, %v", host, err)
		}
	})
}

func TestTheFleetIsWiredWithTheSSHLookup(t *testing.T) {
	old := fleetDeps
	t.Cleanup(func() { fleetDeps = old })
	wireFleetTools()
	if fleetDeps.sshGoes == nil {
		t.Error("the fleet is wired without the ssh lookup, so an alias is never seen")
	}
}
