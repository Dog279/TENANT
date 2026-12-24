package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"tenant/internal/procprotect"
)

const (
	sshLookupTime  = 2 * time.Second
	sshLookupMax   = 8
	sshLookupBytes = 64 << 10
)

var sshAskable = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.:-]{0,252}$`)

type sshOutput struct{ said bytes.Buffer }

func (o *sshOutput) Write(p []byte) (int, error) {
	if o.said.Len()+len(p) > sshLookupBytes {
		return 0, errors.New("ssh -G printed too much")
	}
	return o.said.Write(p)
}

func sshGoes(ctx context.Context, word string) (string, []string, error) {
	if !sshAskable.MatchString(word) {
		return "", nil, errors.New("not a host name ssh is asked about")
	}
	bin, err := exec.LookPath("ssh")
	if err != nil {
		return "", nil, err
	}
	cmd := exec.CommandContext(ctx, bin, "-G", "--", word)
	cmd.Dir, cmd.Env = filepath.Dir(bin), []string{}
	for _, n := range envAllowlist([]string{"SSH_AUTH_SOCK"}, nil).Pass {
		if v := os.Getenv(n); v != "" {
			cmd.Env = append(cmd.Env, n+"="+v)
		}
	}
	cmd.WaitDelay = 200 * time.Millisecond
	out := &sshOutput{}
	cmd.Stdout = out
	if err := procprotect.Run(cmd); err != nil {
		return "", nil, err
	}
	return sshSaid(out.said.String())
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
		r, known := l.said[w]
		if !known {
			if l.left == 0 {
				return names, false
			}
			l.left--
			host, jumps, err := l.goes(ctx, w)
			if errors.Is(err, exec.ErrNotFound) {
				l.goes = nil
				return names, true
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
