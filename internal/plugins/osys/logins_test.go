package osys

import (
	"context"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

var loginCommands = []string{
	"git push", "git -C ~/Documents/r fetch 2>&1", "gh pr list", "gh auth status",
	`cd ~/Documents/r && git add -A && git commit -m "fix(x): y; #1" && git push`,
	"git fetch && git merge --ff-only origin/main && git push", "git push -u origin x",
	"git submodule update --init", "git push &", "git --no-pager -C r pull 2>&1; git status",
	"git clone -q https://git.example.com/x.git r", "git fetch \\\n origin", "git push 2>&1\n",
	"git ls-remote ssh://git.example.com/x", "git lfs pull", "'git' push", "git remote -v; git fetch --prune",
	"gh pr create --title 'fix(x): y' --body 'naïve | text'", "gh api repos/o/r", "git push || git status",
}

var otherCommands = []string{
	"git -c alias.x='!cmd' x; git push", "git bisect run cmd; git push", "git rebase --exec cmd && git push",
	"git config core.hooksPath x && git push", "gh extension exec x; git push", "gh auth token && gh pr list",
	"git submodule foreach cmd", "git submodule --quiet foreach cmd", "git submodule 'foreach' cmd",
	"git ls-remote --upload-pack='cmd;' host:r", "git ls-remote --upl='cmd;' host:r", "git fetch --upload-pack cmd host:r",
	"git push --receive-pack=cmd host:r", "git push --rec=cmd host:r", "git push --exec=cmd host:r", "git push --e=cmd host:r",
	"git push '--exec=cmd' host:r", "git ls-remote --exec=cmd host:r",
	"git clone -u cmd host:r", "git clone -ucmd host:r", "git clone -qu cmd host:r", "git clone -c core.x=y url",
	"git clone -ccore.x=y url", "git clone -qc core.x=y url", "git clone --config core.x=y url", "git clone --conf=core.x=y url",
	"git clone --template=dir url", "git clone --t=dir url",
	"gh repo clone o/r -- -u cmd", "gh repo clone o/r -- --template=dir",
	"gh pr list | head", "git push > log", "git push >log 2>&1", "git push $(cmd)", "git push `cmd`", "git push <<EOF\nx\nEOF",
	"git push $VARIABLE", `git push "$VARIABLE"`, "git push # note", "git push orig\u00edn", "git push\u00a0--exec=cmd",
	"FOO=1 git push", "export PATH=/tmp/x; git push", "env git push", `sh -c "git push"`,
	"/tmp/git push", "./git push", "/usr/bin/git push", `\git push`,
	"git -c core.sshCommand=cmd push", "git push-all", "gh x",
	"git status", "git commit -m x", "git", "gh", "git -C r", "", "  ", "cd x", "cd - && git push", "cd a b && git push", "cd; git push",
	"gh auth login", "gh ssh-key add k", "git credential fill", "gh auth status --show-token",
	"git push # '\ncmd\n#'", "git push <<X\n'\nX\ncmd\n'", `git push $'\'; cmd #'`, "git() { cmd; }; git push", "function git { cmd; }\ngit push",
	"git push\rcmd", "git push\x00", "git push 'x", `git push "x`, "git push x2>&1", "git push 2>&1x", "git push 2>&1>log",
	"(git push)", "{ git push; }", "! git push", "time git push", "git push; cmd", "git push && cmd", "git push\ncmd", "git push & cmd",
	"git push 'a'\\''; cmd'",
}

func TestUsesLogins(t *testing.T) {
	for _, c := range loginCommands {
		if !UsesLogins(c) {
			t.Errorf("%q should use the logins", c)
		}
	}
	for _, c := range otherCommands {
		if UsesLogins(c) {
			t.Errorf("%q must not use the logins", c)
		}
	}
}

func TestUsesLogins_NeverForWhatRunsWithoutAnApproval(t *testing.T) {
	seen := 0
	for _, c := range readOnlyPlain {
		if !ReadOnly(c) {
			continue
		}
		seen++
		if UsesLogins(c) {
			t.Errorf("%q runs without an approval and would get the logins", c)
		}
	}
	if seen < 100 {
		t.Fatalf("only %d read-only commands were checked", seen)
	}
}

func stubPrograms(t *testing.T, marker string) (bin string) {
	t.Helper()
	bin = t.TempDir()
	for name, body := range map[string]string{"git": "exit 0", "gh": "exit 0", "third": ": > '" + marker + "'"} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n"+body+"\n"), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	return bin
}

func TestUsesLogins_RunsNoOtherProgram(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("needs /bin/sh")
	}
	marker := filepath.Join(t.TempDir(), "ran")
	bin, dir := stubPrograms(t, marker), t.TempDir()
	run := func(text string) bool {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, "/bin/sh", "-c", text)
		cmd.Dir, cmd.Env = dir, []string{"PATH=" + bin, "HOME=" + dir}
		_ = cmd.Run()
		if ctx.Err() != nil {
			t.Fatalf("%q did not end", text)
		}
		_, err := os.Stat(marker)
		return err == nil
	}
	if !run("git push; third") {
		t.Fatal("the marker program does not run at all")
	}
	if err := os.Remove(marker); err != nil {
		t.Fatal(err)
	}
	parts := []string{"git push", "git", "gh pr list", "gh", "third", "third", "push", "cd .", " ", " ", " ", "\t", "\n", ";", "&&", "||", "|", "&",
		"'", "'", `"`, `"`, `\`, "\\\n", "#", "$", "`", "(", ")", "{", "}", "<", ">", "2>&1", "=", "x", "-", "*", "~", "!", "\r", "é"}
	rnd := rand.New(rand.NewPCG(748, 5))
	ran := 0
	for i := 0; i < 400000 && ran < 300; i++ {
		text := "git push "
		for n := 2 + rnd.IntN(9); n > 0; n-- {
			text += parts[rnd.IntN(len(parts))]
		}
		if !strings.Contains(text, "third") || !UsesLogins(text) {
			continue
		}
		ran++
		if run(text) {
			t.Fatalf("%q was accepted and ran a third program", text)
		}
	}
	if ran < 100 {
		t.Fatalf("only %d texts were accepted and run", ran)
	}
}

func TestUsesLogins_WhatGitRunsFromItsText(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("needs a POSIX shell")
	}
	git, err := exec.LookPath("git")
	if err != nil {
		t.Skip(err)
	}
	base := t.TempDir()
	env := []string{"PATH=" + os.Getenv("PATH"), "HOME=" + base, "GIT_CONFIG_NOSYSTEM=1", "GIT_TERMINAL_PROMPT=0",
		"GIT_AUTHOR_NAME=op", "GIT_AUTHOR_EMAIL=op@example.com", "GIT_COMMITTER_NAME=op", "GIT_COMMITTER_EMAIL=op@example.com"}
	sh := func(text string) ([]byte, error) {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, "/bin/sh", "-c", text)
		cmd.Dir, cmd.Env = base, env
		return cmd.CombinedOutput()
	}
	setup := "'" + git + `' init -q sub && cd sub && git commit -q --allow-empty -m a && cd .. &&
		git init -q r && cd r && git -c protocol.file.allow=always submodule --quiet add "$HOME/sub" sub && git commit -q -m b && cd .. &&
		git init -q --bare up && mkdir -p tpl/hooks && printf '#!/bin/sh\n: > "$HOME/ran"\n' > tpl/hooks/post-checkout && chmod +x tpl/hooks/post-checkout`
	if out, err := sh(setup); err != nil {
		t.Fatalf("setup: %v %s", err, out)
	}
	mark := filepath.Join(base, "ran")
	for _, text := range []string{
		"git -C r submodule foreach ': > " + mark + "'",
		"git ls-remote --upload-pack=': > " + mark + ";' " + base + "/sub",
		"git -C r push --exec=': > " + mark + ";' " + base + "/up HEAD:refs/heads/x",
		"git clone -u ': > " + mark + ";' file://" + base + "/sub c1",
		"git clone --template=" + base + "/tpl file://" + base + "/sub c2",
	} {
		_ = os.Remove(mark)
		out, _ := sh(text)
		if _, err := os.Stat(mark); err != nil {
			t.Errorf("this git no longer runs the program that %q names; the rule against it may go: %s", text, out)
		}
		if UsesLogins(text) {
			t.Errorf("%q makes git run a program and would get the logins", text)
		}
	}
}
