//go:build darwin

package sandbox

import (
	"context"
	"net"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestSeatbelt_NetNoneBlocksLoopbackListeners(t *testing.T) {
	b := seatbeltOrSkip(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Skipf("cannot listen on loopback: %v", err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			_ = c.Close()
		}
	}()
	port := strconv.Itoa(ln.Addr().(*net.TCPAddr).Port)
	probe := Command{Shell: "nc -z -w 2 127.0.0.1 " + port}
	base := Policy{WorkDir: t.TempDir(), Limits: Limits{Wall: 10 * time.Second}}

	full := base
	full.Network = NetFull
	if res, _ := b.Run(context.Background(), probe, full); res.ExitCode != 0 {
		t.Fatalf("legit twin: with full network the loopback probe must connect: %+v", res)
	}

	none := base
	none.Network = NetNone
	res, err := b.Run(context.Background(), probe, none)
	if err != nil {
		t.Fatal(err)
	}
	if !res.Contained() {
		t.Fatalf("NetNone must block connecting to a loopback listener (the dashboard API): %+v", res)
	}
}

func TestSeatbelt_NetAllowlistFailsClosed(t *testing.T) {
	b := seatbeltOrSkip(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Skipf("cannot listen on loopback: %v", err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			_ = c.Close()
		}
	}()
	port := strconv.Itoa(ln.Addr().(*net.TCPAddr).Port)
	pol := Policy{WorkDir: t.TempDir(), Network: NetAllowlist, Allow: []string{"127.0.0.1"},
		Limits: Limits{Wall: 10 * time.Second}}
	res, err := b.Run(context.Background(), Command{Shell: "nc -z -w 2 127.0.0.1 " + port}, pol)
	if err != nil {
		t.Fatal(err)
	}
	if !res.Contained() {
		t.Fatalf("NetAllowlist must fail closed until an allowlist is enforced: %+v", res)
	}
}

func TestAttributeDenial(t *testing.T) {
	for _, tc := range []struct {
		name, out string
		network   NetworkMode
		want      string
	}{
		{"a word of the command's own, network open", "connect\ncat: /h/.ssh/id: Operation not permitted", NetInherit, "filesystem"},
		{"on the same line, network open", "connect cat: /h/.ssh/id: Operation not permitted", NetFull, "filesystem"},
		{"a word of the command's own, network cut", "connect\ncat: /h/.ssh/id: Operation not permitted", NetNone, "filesystem"},
		{"network cut", "nc: connectx to 127.0.0.1 port 1 failed: Operation not permitted", NetNone, "network"},
		{"both", "nc: connect: Operation not permitted\ncat: /h/.ssh/id: Operation not permitted", NetNone, "filesystem network"},
		{"both, the lookup failed", "curl: (6) Could not resolve host: x\ncat: /h/.ssh/id: Operation not permitted", NetNone, "filesystem network"},
		{"no refusal", "Could not resolve host: x", NetInherit, ""},
	} {
		var kinds []string
		for _, v := range attributeDenial(tc.out, Policy{Network: tc.network}) {
			kinds = append(kinds, v.Kind)
		}
		if got := strings.Join(kinds, " "); got != tc.want {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.want)
		}
	}
}
