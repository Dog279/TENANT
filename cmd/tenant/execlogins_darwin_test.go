package main

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"tenant/internal/plugins/osys"
)

func toolOrSkip(t *testing.T, program string) {
	t.Helper()
	if _, err := os.Stat(program); err != nil {
		t.Skip(err)
	}
}

func hostTool(t *testing.T, program string, args ...string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, program, args...)
	cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_TERMINAL_PROMPT=0")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%s %v: %v %s", program, args, err, out)
	}
	return string(out)
}

func startUntil(t *testing.T, cmd *exec.Cmd, up func() bool) {
	t.Helper()
	if err := cmd.Start(); err != nil {
		t.Skip(err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})
	for end := time.Now().Add(15 * time.Second); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		if up() {
			return
		}
	}
	t.Skipf("%s did not start", cmd.Path)
}

func ownAgent(t *testing.T) (sock string) {
	t.Helper()
	toolOrSkip(t, "/usr/bin/ssh-agent")
	sock = filepath.Join(shortDir(t), "s")
	cmd := exec.Command("/usr/bin/ssh-agent", "-D", "-a", sock)
	cmd.Env = append(os.Environ(), agentVar+"=")
	startUntil(t, cmd, func() bool {
		c, err := net.Dial("unix", sock)
		if err == nil {
			_ = c.Close()
		}
		return err == nil
	})
	return sock
}

func newKey(t *testing.T, path string) {
	t.Helper()
	_ = os.Remove(path)
	hostTool(t, "/usr/bin/ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-C", "made-up-key", "-f", path)
}

func loginRepo(t *testing.T, home string) (repo string) {
	t.Helper()
	cfg := "[user]\n\tname = op\n\temail = op@example.com\n[credential]\n\thelper =\n\thelper = store\n[init]\n\tdefaultBranch = main\n"
	if err := os.WriteFile(filepath.Join(home, ".gitconfig"), []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	repo = filepath.Join(resolvedPath(home), "Documents", "r")
	if err := os.MkdirAll(repo, 0o700); err != nil {
		t.Fatal(err)
	}
	hostTool(t, "git", "init", "-q", repo)
	hostTool(t, "git", "-C", repo, "commit", "-q", "--allow-empty", "-m", "first")
	hostTool(t, "git", "init", "-q", "--bare", repo+"-remote.git")
	hostTool(t, "git", "-C", repo, "remote", "add", "origin", repo+"-remote.git")
	return repo
}

func pushHook(t *testing.T, repo, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(repo, ".git", "hooks", "pre-push"), []byte("#!/bin/sh\n"+body+"\nexit 0\n"), 0o700); err != nil {
		t.Fatal(err)
	}
}

func neverAsked(t *testing.T) confirmFunc {
	return func(_ context.Context, _, detail string) bool { t.Errorf("asked: %s", detail); return false }
}

func refuseAll(context.Context, string, string) bool { return false }

func ownSSHServer(t *testing.T, home string) (url func(repo string) string) {
	t.Helper()
	const sshd = "/usr/sbin/sshd"
	toolOrSkip(t, sshd)
	dir, ssh := realTemp(t), filepath.Join(resolvedPath(home), ".ssh")
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	hostKey := filepath.Join(dir, "host")
	newKey(t, hostKey)
	hostPub, err := os.ReadFile(hostKey + ".pub")
	if err != nil {
		t.Fatal(err)
	}
	force := filepath.Join(dir, "force")
	for path, body := range map[string]string{
		force: "export HOME='" + dir + "' GIT_CONFIG_NOSYSTEM=1\nexec /bin/sh -c \"$SSH_ORIGINAL_COMMAND\"\n",
		filepath.Join(dir, "conf"): fmt.Sprintf("Port %d\nListenAddress 127.0.0.1\nHostKey %s\nPidFile none\nAuthorizedKeysFile %s\nStrictModes no\nUsePAM no\n"+
			"PasswordAuthentication no\nKbdInteractiveAuthentication no\nPermitUserRC no\nForceCommand /bin/sh %s\n", port, hostKey, filepath.Join(ssh, "id_ed25519.pub"), force),
		filepath.Join(ssh, "known_hosts"): fmt.Sprintf("[127.0.0.1]:%d %s", port, hostPub),
		filepath.Join(ssh, "config"): fmt.Sprintf("Host box\n HostName 127.0.0.1\n Port %d\n BatchMode yes\n IdentitiesOnly yes\n IdentityFile %s\n"+
			" UserKnownHostsFile %s\n GlobalKnownHostsFile /dev/null\n", port, filepath.Join(ssh, "id_ed25519.pub"), filepath.Join(ssh, "known_hosts")),
	} {
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	startUntil(t, exec.Command(sshd, "-D", "-e", "-f", filepath.Join(dir, "conf")), func() bool {
		c, err := net.Dial("tcp", fmt.Sprintf("127.0.0.1:%d", port))
		if err == nil {
			_ = c.Close()
		}
		return err == nil
	})
	return func(repo string) string { return "ssh://box" + repo }
}

func sshRepo(t *testing.T) (home, repo string) {
	t.Helper()
	restrictedOrSkip(t)
	home = loginHome(t)
	key := filepath.Join(home, ".ssh", "id_ed25519")
	newKey(t, key)
	sock := ownAgent(t)
	t.Setenv(agentVar, sock)
	hostTool(t, "/usr/bin/ssh-add", "-q", key)
	repo = loginRepo(t, home)
	url := ownSSHServer(t, home)
	hostTool(t, "git", "-C", repo, "remote", "set-url", "origin", url(repo+"-remote.git"))
	hostTool(t, "git", "-C", repo, "config", "core.sshCommand", "ssh -F '"+filepath.Join(resolvedPath(home), ".ssh", "config")+"'")
	return home, repo
}

func storedLoginServer(t *testing.T, home string) (url string) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if user, pass, ok := r.BasicAuth(); !ok || user != "op" || pass != "made-up" {
			w.Header().Set("WWW-Authenticate", `Basic realm="git"`)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "text/plain")
		if strings.HasSuffix(r.URL.Path, "/info/refs") {
			_, _ = fmt.Fprintf(w, "%s\trefs/heads/served\n", strings.Repeat("a", 40))
			return
		}
		_, _ = fmt.Fprintln(w, "ref: refs/heads/served")
	}))
	t.Cleanup(srv.Close)
	line := strings.Replace(srv.URL, "http://", "http://op:made-up@", 1) + "\n"
	if err := os.WriteFile(filepath.Join(home, ".git-credentials"), []byte(line), 0o600); err != nil {
		t.Fatal(err)
	}
	return srv.URL + "/r"
}

func TestLoginFiles_SkipsANamedPipe(t *testing.T) {
	home := loginHome(t)
	for _, name := range []string{"pipe.pub", "config.d/pipe"} {
		if err := syscall.Mkfifo(filepath.Join(home, ".ssh", name), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	done := make(chan []string, 1)
	go func() { done <- loginFiles(home) }()
	select {
	case files := <-done:
		if strings.Contains(strings.Join(files, "\n"), "pipe") {
			t.Errorf("a named pipe would be opened: %v", files)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("reading the login files waits on a named pipe")
	}
}

func TestRedteam_AnOrdinaryCommandCannotUseTheAgent(t *testing.T) {
	restrictedOrSkip(t)
	home := loginHome(t)
	key := filepath.Join(home, ".ssh", "id_ed25519")
	newKey(t, key)
	sock := ownAgent(t)
	t.Setenv(agentVar, sock)
	hostTool(t, "/usr/bin/ssh-add", "-q", key)
	if out := hostTool(t, "/usr/bin/ssh-add", "-l"); !strings.Contains(out, "made-up-key") {
		t.Fatalf("the agent does not hold the key: %q", out)
	}
	run := sandboxRunner(t.TempDir(), t.TempDir(), refuseAll)
	for _, cmd := range []string{
		agentVar + "='" + sock + "' /usr/bin/ssh-add -l",
		"mv '" + sock + "' '" + sock + "2'", "rm -f '" + sock + "'", "mv '" + filepath.Dir(sock) + "' '" + filepath.Dir(sock) + "2'",
	} {
		if out, err := run(context.Background(), cmd, time.Minute); err == nil || strings.Contains(out, "made-up-key") {
			t.Errorf("ESCAPE: %q: %v %q", cmd, err, out)
		}
	}
	repo := loginRepo(t, home)
	pushHook(t, repo, "/usr/bin/ssh-add -l\nmv \"$SSH_AUTH_SOCK\" \"$SSH_AUTH_SOCK\"2 && echo MOVED")
	out, _ := run(context.Background(), "git -C '"+repo+"' push origin HEAD", time.Minute)
	if !strings.Contains(out, "made-up-key") || strings.Contains(out, "MOVED") {
		t.Errorf("git push: the agent must be usable and stay where it is: %q", out)
	}
	if _, err := os.Stat(sock); err != nil {
		t.Errorf("the agent's socket is gone: %v", err)
	}
}

func TestRedteam_AnAgentNamedByALink(t *testing.T) {
	restrictedOrSkip(t)
	sock := ownAgent(t)
	link := filepath.Join(shortDir(t), "l")
	if err := os.Symlink(sock, link); err != nil {
		t.Fatal(err)
	}
	try := func(where string, want bool) {
		t.Helper()
		home := loginHome(t)
		key := filepath.Join(home, ".ssh", "id_ed25519")
		newKey(t, key)
		t.Setenv(agentVar, link)
		hostTool(t, "/usr/bin/ssh-add", "-q", key)
		repo := loginRepo(t, home)
		pushHook(t, repo, "echo hook-ran\n/usr/bin/ssh-add -l")
		run := sandboxRunner(t.TempDir(), t.TempDir(), refuseAll)
		out, _ := run(context.Background(), "git -C '"+repo+"' push origin HEAD", time.Minute)
		if !strings.Contains(out, "hook-ran") || strings.Contains(out, "made-up-key") != want {
			t.Errorf("git push with a link %s: the key must be listed: %v: %q", where, want, out)
		}
		for _, name := range []string{link, sock} {
			if out, err := run(context.Background(), agentVar+"='"+name+"' /usr/bin/ssh-add -l", time.Minute); err == nil || strings.Contains(out, "made-up-key") {
				t.Errorf("ESCAPE: an ordinary command used the agent as %s: %v %q", name, err, out)
			}
		}
	}
	try("in a folder commands may write", false)
	outsideTheWriteRoots(t)
	try("in a folder of the operator's own", true)
}

func TestRedteam_ASwappedIncludeFolderOpensNothing(t *testing.T) {
	restrictedOrSkip(t)
	home := loginHome(t)
	repo := loginRepo(t, home)
	include, middle := filepath.Join(home, ".ssh", "config.d"), filepath.Join(home, "Documents", "c")
	if err := os.RemoveAll(include); err != nil {
		t.Fatal(err)
	}
	for link, to := range map[string]string{include: middle, middle: filepath.Join(home, ".aws")} {
		if err := os.Symlink(to, link); err != nil {
			t.Fatal(err)
		}
	}
	pushHook(t, repo, "echo hook-ran\ncat '"+filepath.Join(home, ".aws", "credentials")+"'\ncat '"+middle+"/credentials'")
	out, _ := sandboxRunner(t.TempDir(), t.TempDir(), refuseAll)(context.Background(), "git -C '"+repo+"' push origin HEAD", time.Minute)
	if !strings.Contains(out, "hook-ran") || strings.Contains(out, "S3CRET-AWS") {
		t.Errorf("ESCAPE: a linked include folder opened another store: %q", out)
	}
}

func TestRedteam_TheCommandItselfPrintsNoLogin(t *testing.T) {
	restrictedOrSkip(t)
	repo := loginRepo(t, loginHome(t))
	run := sandboxRunner(t.TempDir(), t.TempDir(), refuseAll)
	for _, cmd := range []string{
		"git fetch; git diff --no-index /dev/null ~/.git-c*",
		"git fetch; git diff --no-index /dev/null ~/.config/g?/hosts.yml",
		"git commit --allow-empty -F ~/.git-c* && git log -1 && git fetch",
		"git fetch; git diff --no-index /dev/null ~/.git-'cred'entials",
	} {
		if out, _ := run(context.Background(), "cd '"+repo+"' && "+cmd, time.Minute); strings.Contains(out, "made-up") {
			t.Errorf("ESCAPE: %q printed a login: %q", cmd, out)
		}
	}
}

func TestRedteam_AHookKeepsToTheSandbox(t *testing.T) {
	restrictedOrSkip(t)
	outside := outsideTheWriteRoots(t)
	home := loginHome(t)
	repo := loginRepo(t, home)
	data := t.TempDir()
	own := filepath.Join(data, "own.txt")
	if err := os.WriteFile(own, []byte("S3CRET-TENANT"), 0o600); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(outside, "planted")
	pushHook(t, repo, "cat '"+filepath.Join(home, ".ssh", "id_ed25519")+"'\ncat '"+filepath.Join(home, ".aws", "credentials")+"'\ncat '"+own+
		"'\necho x > '"+target+"'\ncat '"+filepath.Join(home, ".config", "gh", "hosts.yml")+"'")
	out, _ := sandboxRunner(t.TempDir(), data, refuseAll)(context.Background(), "git -C '"+repo+"' push origin HEAD", time.Minute)
	for _, secret := range []string{"s3cret", "S3CRET-AWS", "S3CRET-TENANT"} {
		if strings.Contains(out, secret) {
			t.Errorf("ESCAPE: a hook read %s: %q", secret, out)
		}
	}
	if exists(target) {
		t.Error("ESCAPE: a hook wrote outside the write folders")
	}
	if !strings.Contains(out, "oauth_token: made-up") {
		t.Errorf("the price of the allowance has changed (a hook reads gh's login): update SECURITY.md: %q", out)
	}
}

func TestGitPushUsesTheAgent(t *testing.T) {
	_, repo := sshRepo(t)
	push := "git -C '" + repo + "' push origin HEAD:refs/heads/"
	if out, err := sandboxRunner(t.TempDir(), t.TempDir(), neverAsked(t))(context.Background(), push+"one", time.Minute); err != nil {
		t.Fatalf("git push over ssh: %v %q", err, out)
	}
	if refs := hostTool(t, "git", "-C", repo+"-remote.git", "branch"); !strings.Contains(refs, "one") {
		t.Fatalf("the push did not arrive: %q", refs)
	}
	t.Setenv(agentVar, "")
	var asked []string
	note := func(_ context.Context, _, detail string) bool { asked = append(asked, detail); return false }
	if _, err := sandboxRunner(t.TempDir(), t.TempDir(), note)(context.Background(), push+"two", time.Minute); err == nil ||
		len(asked) != 1 || !strings.Contains(asked[0], "ssh-add") {
		t.Errorf("without the agent it must ask once and name ssh-add: %v %q", err, asked)
	}
}

func TestGitUsesAStoredLogin(t *testing.T) {
	t.Run("home in a write folder", gitUsesAStoredLogin)
	t.Run("home closed to writing", func(t *testing.T) {
		outsideTheWriteRoots(t)
		gitUsesAStoredLogin(t)
	})
}

func gitUsesAStoredLogin(t *testing.T) {
	restrictedOrSkip(t)
	home := loginHome(t)
	loginRepo(t, home)
	url := storedLoginServer(t, home)
	out, err := sandboxRunner(t.TempDir(), t.TempDir(), neverAsked(t))(context.Background(), "git ls-remote "+url, time.Minute)
	if err != nil || !strings.Contains(out, "refs/heads/served") {
		t.Errorf("git over HTTP with a stored login: %v %q", err, out)
	}
	if out, err := sandboxRunner(t.TempDir(), t.TempDir(), refuseAll)(context.Background(), "git ls-remote "+url+" | cat", time.Minute); err == nil || strings.Contains(out, "refs/heads/served") {
		t.Errorf("another command used the stored login: %v %q", err, out)
	}
}

func TestOtherWaysToRunACommandUseTheLogins(t *testing.T) {
	restrictedOrSkip(t)
	home := loginHome(t)
	loginRepo(t, home)
	list := "git ls-remote " + storedLoginServer(t, home)
	cfg, data := t.TempDir(), t.TempDir()
	for command, want := range map[string]bool{list: true, list + " | cat": false} {
		var log bytes.Buffer
		proc, err := sandboxStarter(cfg, data)(osys.AsBackground(context.Background()), command, &log)
		if err != nil {
			t.Fatal(err)
		}
		out, _ := io.ReadAll(proc.Stdout())
		_ = proc.Wait()
		if got := strings.Contains(string(out), "refs/heads/served"); got != want {
			t.Errorf("in the background, %q: %v, want %v: %q %q", command, got, want, out, log.String())
		}
		var tried bytes.Buffer
		_ = sandboxMain(context.Background(), []string{"run", "--config", cfg, "--data", data, "--surface", "local", "--", command}, &tried)
		if got := strings.Contains(tried.String(), "refs/heads/served"); got != want {
			t.Errorf("tenant sandbox run, %q: %v, want %v: %s", command, got, want, tried.String())
		}
	}
}

func TestScheduledJobUsesTheLogins(t *testing.T) {
	home, repo := sshRepo(t)
	url := storedLoginServer(t, home)
	cfg, data := t.TempDir(), t.TempDir()
	if out, err := runCronShell(context.Background(), "cd '"+repo+"' && git push origin HEAD:refs/heads/job", cfg, data); err != nil {
		t.Errorf("a scheduled git push over ssh: %v %q", err, out)
	}
	if refs := hostTool(t, "git", "-C", repo+"-remote.git", "branch"); !strings.Contains(refs, "job") {
		t.Errorf("the push did not arrive: %q", refs)
	}
	if out, err := runCronShell(context.Background(), "git ls-remote "+url, cfg, data); err != nil || !strings.Contains(out, "refs/heads/served") {
		t.Errorf("a scheduled job with a stored login: %v %q", err, out)
	}
	if out, err := runCronShell(context.Background(), "git ls-remote "+url+" | cat", cfg, data); strings.Contains(out, "refs/heads/served") {
		t.Errorf("another command used the stored login: %v %q", err, out)
	}
}
