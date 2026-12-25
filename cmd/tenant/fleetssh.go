package main

import (
	"context"
	"errors"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"tenant/internal/sandbox"
)

const (
	sshLookupTime  = 2 * time.Second
	sshLookupMax   = 8
	sshLookupBytes = 64 << 10
)

var sshAskable = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.:-]{0,252}$`)

func sshGoes(ctx context.Context, word string) (string, []string, error) {
	if !sshAskable.MatchString(word) {
		return "", nil, errors.New("not a host name ssh is asked about")
	}
	bin, err := exec.LookPath("ssh")
	if err != nil {
		return "", nil, err
	}
	backend, _ := builtinExec()
	be, err := readyBackend(ctx, backend)
	if err != nil {
		return "", nil, err
	}
	res, err := be.Run(ctx, sandbox.Command{Args: []string{bin, "-G", "--", word}}, sandbox.Policy{
		StartDir: filepath.Dir(bin),
		Network:  sandbox.NetNone,
		Env:      envAllowlist([]string{"SSH_AUTH_SOCK"}, nil),
		Limits:   sandbox.Limits{MaxOutputBytes: sshLookupBytes},
		Enforce:  true,
	})
	switch {
	case err != nil:
		return "", nil, err
	case res.TimedOut || res.ExitCode != 0:
		return "", nil, errors.New("ssh -G failed")
	case len(res.Output) > sshLookupBytes:
		return "", nil, errors.New("ssh -G printed too much")
	}
	return sshSaid(res.Output)
}

func sshSaid(text string) (string, []string, error) {
	host, jumps := "", []string(nil)
	for line := range strings.Lines(text) {
		key, value, _ := strings.Cut(strings.TrimSpace(line), " ")
		switch key {
		case "hostname":
			host = strings.ToLower(strings.TrimSuffix(strings.Trim(value, "[]"), "."))
		case "proxyjump":
			if value != "none" {
				jumps = strings.Split(value, ",")
			}
		}
	}
	if host == "" {
		return "", nil, errors.New("ssh -G named no host")
	}
	return host, jumps, nil
}

type sshRoute struct {
	host  string
	jumps []string
}

type sshLookup struct {
	goes func(ctx context.Context, word string) (string, []string, error)
	said map[string]sshRoute
	left int
	path bool
	none bool
}

func (l *sshLookup) names(ctx context.Context, word string) (names []string, sure bool) {
	if l.goes == nil {
		return nil, true
	}
	queue := []string{word}
	for i := 0; i < len(queue); i++ {
		w := queue[i]
		if !sshAskable.MatchString(w) || slices.Contains(queue[:i], w) {
			continue
		}
		if l.none {
			return names, !l.path
		}
		r, known := l.said[w]
		if !known {
			if l.left == 0 {
				return names, false
			}
			l.left--
			host, jumps, err := l.goes(ctx, w)
			if errors.Is(err, exec.ErrNotFound) {
				l.none = true
				return names, !l.path
			}
			if err != nil {
				return names, false
			}
			r = sshRoute{host: host, jumps: jumps}
			l.said[w] = r
		}
		names = append(names, r.host)
		for _, j := range r.jumps {
			names, queue = append(names, sshHost(j)), append(queue, sshWord(j))
		}
	}
	return names, true
}
