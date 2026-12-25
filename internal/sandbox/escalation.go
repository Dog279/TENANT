package sandbox

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"
	"unicode"
)

type TierEscalator interface {
	RunGranted(ctx context.Context, cmd Command, pol Policy, refused Result) (Result, error)
}

type EscalationBinder interface {
	GrantedRunHash(ctx context.Context, cmd Command, pol Policy, refused Result) (string, error)
}

type PinnedEscalator interface {
	RunGrantedAs(ctx context.Context, cmd Command, pol Policy, refused Result, approved string) (Result, error)
}

var errApprovalStale = errors.New("what would run is no longer what was approved (the command, a mount, the network or the image changed after the approval); nothing was run. Ask again to approve the run as it is now")

var escalationNow = time.Now

type shellReporter interface{ CommandShell() string }

func commandShellOf(b Backend) string {
	if r, ok := b.(shellReporter); ok {
		return r.CommandShell()
	}
	return shellName(runtime.GOOS)
}

const EscalationTTL = 2 * time.Minute

type EscalationTicket struct {
	Hash    string
	Expires time.Time
}

func NewEscalationTicket(hash string, now time.Time) EscalationTicket {
	return EscalationTicket{Hash: hash, Expires: now.Add(EscalationTTL)}
}

func (t EscalationTicket) Valid(hash string, now time.Time) bool {
	return hash != "" && t.Hash == hash && now.Before(t.Expires)
}

func EscalationHash(interpreter string, argv []string, mounts []string, network, imageDigest string) string {
	h := sha256.New()
	write := func(tag, s string) {
		fmt.Fprintf(h, "%s:%d:", tag, len(s))
		h.Write([]byte(s))
	}
	write("interp", interpreter)
	for _, a := range argv {
		write("argv", a)
	}
	for _, m := range mounts {
		write("mount", m)
	}
	write("net", network)
	write("image", imageDigest)
	return hex.EncodeToString(h.Sum(nil))
}

func EscapeControl(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r == '\n':
			b.WriteString(`\n`)
		case r == '\r':
			b.WriteString(`\r`)
		case r == '\t':
			b.WriteString(`\t`)
		case r == 0x1b:
			b.WriteString(`\x1b`)
		case r == 0x7f || unicode.IsControl(r) || r == '\uFEFF' || r == '\u200b' || r == '\u200e' || r == '\u200f' || r == '\u202e':
			if r <= 0xff {
				fmt.Fprintf(&b, `\x%02x`, r)
			} else {
				fmt.Fprintf(&b, `\u%04x`, r)
			}
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

const hostRerun = "; approving re-runs the command on the host, with no file and no network boundary"

func RiskSummary(b Backend, cmd Command, refused Result) string {
	kinds := map[string]Violation{}
	for _, v := range refused.Violations {
		if _, seen := kinds[v.Kind]; !seen {
			kinds[v.Kind] = v
		}
	}
	_, tier := b.(TierEscalator)
	var parts []string
	if v, ok := kinds["program"]; ok {
		parts = append(parts, "program: "+v.Detail+"; approving runs the command on the HOST, unconfined, under "+shellName(runtime.GOOS)+", exactly as shown")
	}
	if v, ok := kinds["filesystem"]; ok {
		switch {
		case tier && v.Path != "":
			parts = append(parts, "filesystem: "+v.Detail+"; approving grants this one command write access to "+grantScope(v.Path)+", still inside the sandbox")
		case tier:
			parts = append(parts, "filesystem: "+v.Detail+"; the refusal names no path the sandbox can grant, so there is nothing to approve")
		default:
			parts = append(parts, "filesystem: "+v.Detail)
		}
	}
	if v, ok := kinds["network"]; ok {
		if tier {
			parts = append(parts, "network: "+v.Detail+"; approving gives this one command the network (full: the host's loopback, LAN and tailnet are reachable), still inside the sandbox")
		} else {
			parts = append(parts, "network: "+v.Detail)
		}
	}
	if v, ok := kinds["sandbox"]; ok {
		parts = append(parts, v.Detail)
	}
	if len(parts) == 0 {
		return "nothing to approve: the refusal is a limit (timeout, memory, output cap), which re-running cannot change"
	}
	said := strings.Join(parts, " | ")
	if _, program := kinds["program"]; program || !tier {
		said += hostRerun
	}
	return said
}

func grantScope(path string) string {
	if strings.HasSuffix(path, string(filepath.Separator)) {
		return path
	}
	return filepath.Dir(path) + string(filepath.Separator) + "…"
}

var containerPathRe = regexp.MustCompile(`(^|[\s'"(\[:])(/[^\s'"():\[\]]+)`)

func refusedPathIn(output string) string {
	m := containerPathRe.FindStringSubmatch(output)
	if m == nil {
		return ""
	}
	p := strings.TrimRight(m[2], ".,;")
	if p == "/" || strings.HasPrefix(p, "/dev/") || strings.HasPrefix(p, "/proc/") {
		return ""
	}
	return p
}

func hostPathFor(ctr, goos string) string {
	if goos != "windows" {
		return ctr
	}
	rest, ok := strings.CutPrefix(ctr, "/mnt/")
	if !ok || rest == "" {
		return ""
	}
	drive := rest[0]
	if !isDriveLetter(drive) || (len(rest) > 1 && rest[1] != '/') {
		return ""
	}
	tail := strings.TrimPrefix(rest[1:], "/")
	return strings.ToUpper(string(drive)) + `:\` + strings.ReplaceAll(tail, "/", `\`)
}

func (s containerSpec) hostPathOf(ctr string) string { return hostPathFor(ctr, runtime.GOOS) }

func (s containerSpec) mounted(host string) bool {
	if withinHost(host, s.work.host) {
		return true
	}
	for _, m := range s.mounts {
		if withinHost(host, m.host) {
			return true
		}
	}
	for _, a := range s.aliases {
		if named := s.hostPathOf(a.ctr); named != "" && withinHost(host, named) {
			return true
		}
	}
	return false
}
