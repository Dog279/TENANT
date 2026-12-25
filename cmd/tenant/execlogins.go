package main

import (
	"bytes"
	"cmp"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"tenant/internal/plugins/osys"
	"tenant/internal/sandbox"
)

const (
	agentVar       = "SSH_AUTH_SOCK"
	loginFilesMax  = 64
	loginFileBytes = 64 << 10
)

func agentPath() string {
	if p := os.Getenv(agentVar); filepath.IsAbs(p) {
		return filepath.Clean(p)
	}
	return ""
}

func givesAgent(env sandbox.EnvPolicy) bool {
	if sock, set := env.Set[agentVar]; set {
		own := agentPath()
		return own != "" && slices.Contains([]string{own, resolvedPath(own)}, filepath.Clean(sock))
	}
	return slices.Contains(env.Pass, agentVar)
}

func (s *execProfileStore) gitLogins(surface string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, name := range []string{surface, "default"} {
		if on := s.m[name].GitLogins; on != nil {
			return *on
		}
	}
	return true
}

func (p execProfile) gitLogins(surface string) bool {
	return p.Builtin && p.Backend == "restricted" && p.Policy.Network != sandbox.NetNone && defaultExecProfiles.gitLogins(surface)
}

func withLogins(p execProfile, surface, command string) execProfile {
	home, err := os.UserHomeDir()
	if err != nil || !p.gitLogins(surface) {
		return p
	}
	p.Policy.Logins = sandbox.LoginsOffered
	if !osys.UsesLogins(command) {
		return p
	}
	p.Policy.Logins = sandbox.LoginsGiven
	opens := loginFiles(home)
	sock := cmp.Or(p.Policy.Env.Set[agentVar], agentPath())
	if fi, err := os.Stat(sock); err == nil && filepath.IsAbs(sock) && fi.Mode()&os.ModeSocket != 0 {
		p.Policy.Env.Pass = slices.Concat(p.Policy.Env.Pass, []string{agentVar})
		opens = append(opens, sock)
	}
	o, _ := defaultExecProfiles.lookup(surface)
	closed, stores := expandRoots(o.DenyRoots), homeCredentialStores()
	for _, d := range p.Policy.DenyRoots {
		if d != sock && !slices.Contains(stores, d) {
			closed = append(closed, d)
		}
	}
	p.Policy.Opens = slices.DeleteFunc(opens, func(f string) bool {
		return osys.Roots{Deny: closed}.Check(f, false) != nil
	})
	return p
}

func loginFiles(home string) []string {
	ssh, gh := resolvedPath(filepath.Join(home, ".ssh")), filepath.Join(home, ".config", "gh")
	files := []string{filepath.Join(ssh, "config"), filepath.Join(ssh, "known_hosts"), filepath.Join(ssh, "known_hosts2"),
		filepath.Join(ssh, "config.d"), filepath.Join(home, ".git-credentials")}
	files = append(files, filesIn(ssh, ".pub")...)
	if more := resolvedPath(filepath.Join(ssh, "config.d")); inside(more, ssh) {
		files = append(files, filesIn(more, "")...)
	}
	if _, token := ghLogin(gh); token {
		files = append(files, filepath.Join(gh, "hosts.yml"), filepath.Join(gh, "config.yml"))
	}
	return files
}

func filesIn(dir, suffix string) []string {
	f, err := os.Open(dir)
	if err != nil {
		return nil
	}
	defer f.Close()
	entries, _ := f.ReadDir(1024)
	var out []string
	for _, e := range entries {
		path := filepath.Join(dir, e.Name())
		if !strings.HasSuffix(path, suffix) || len(out) == loginFilesMax {
			continue
		}
		if b, ok := smallFile(path); ok && !bytes.Contains(b, []byte("PRIVATE KEY")) {
			out = append(out, path)
		}
	}
	return out
}

func ghLogin(dir string) (exists, token bool) {
	b, ok := smallFile(filepath.Join(dir, "hosts.yml"))
	return ok, bytes.Contains(b, []byte("oauth_token:"))
}

const ghAsksText = "gh: its login is not in ~/.config/gh/hosts.yml, so gh asks each time and fails in a scheduled job; " +
	"gh auth login --insecure-storage keeps it there, readable by your other programs"

func ghLoginLines(ps []surfaceProbe) []string {
	home, err := os.UserHomeDir()
	if err != nil || !slices.ContainsFunc(ps, func(p surfaceProbe) bool { return p.GitLogins && p.Mode == refusalMode(true) }) {
		return nil
	}
	if exists, token := ghLogin(filepath.Join(home, ".config", "gh")); !exists || token {
		return nil
	}
	return []string{ghAsksText}
}

func smallFile(path string) ([]byte, bool) {
	if fi, err := os.Stat(path); err != nil || !fi.Mode().IsRegular() || fi.Size() > loginFileBytes {
		return nil, false
	}
	b, err := os.ReadFile(path)
	return b, err == nil
}
