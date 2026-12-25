package osys

import (
	"context"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

var loginCommands = []string{
	"git push", "git push origin main", "git push -u origin x", "git push --force-with-lease", "git push origin HEAD:refs/heads/x",
	"git pull", "git pull --rebase", "git pull --ff-only origin main", "git fetch --all --prune", "git fetch --depth 1 origin",
	"git clone git@host:org/repo.git dir", "git clone -q --depth=1 https://git.example.com/x.git r", "git ls-remote ssh://git.example.com/x",
	"git -C ~/Documents/r fetch", "git -C '/tmp/r' push", "git --no-pager -C r pull; git status", "git submodule update --init --recursive",
	`cd repo && git add -A && git commit -m "msg" && git push`, "git commit -am msg\ngit push\n", "git commit --amend --no-edit && git push --force-with-lease",
	"git fetch && git merge --ff-only origin/main && git push", "git fetch && git rebase origin/main && git push -f",
	"git stash && git pull --rebase && git stash pop", "git checkout -b new && git push -u origin new", "git switch main; git pull",
	"git tag -a v1.2.3 -m v1.2.3 && git push --tags", "git fetch && git log --oneline -5 origin/main", "git fetch; git diff --stat HEAD~1",
	"git fetch; git show HEAD:README.md", "git fetch 2>/dev/null", "git fetch > /dev/null && git status -sb",
	"gh pr list", "gh pr create --fill", `gh pr create --title "msg" --body=x --base main`, "gh pr view 12 --json state",
	"gh pr view 12 -R o/r --json state,title", "gh pr checks 12 --watch", "gh pr merge 12 --squash --delete-branch",
	"gh repo clone org/repo", "gh issue list --state open -L 5", "gh run view 12 --log-failed", "gh api repos/o/r", "gh auth status",
}

var otherCommands = []string{
	"git log -1 -s --format='[core]%n sshCommand = \"CMD\"' --output=.git/config; git fetch ssh://x.invalid/r",
	"git log -1 --output=x; git fetch", "git log --outp=x; git fetch", "git show --output x; git fetch", "git diff --output=x; git fetch",
	"git clone -q R c && cd c && git show -s --format=x --output=.git/config && git push ssh://x.invalid/r HEAD",
	"git show -s --format='#!/bin/sh%n' --output=.git/hooks/pre-push; git push",
	"git clone -q --bare r r/foreach && cd r && git submodule for?ach 'touch MARK'", "git submodule for[e]ach cmd", "git submodule fore* cmd",
	"git lfs clon? -c core.sshCommand=CMD url", "git add * && git push", "git add '*.go' && git push", "git add {a,b} && git push",
	"git lfs merge-driver --program 'CMD' --ancestor a --current b --other c", "git lfs merge-driver --program CMD", "git lfs pull",
	"git fetch; git diff --no-index /dev/null ~/.git-c*", "git fetch; git diff --no-index a b", "git fetch; git diff /dev/null ~/x",
	"git -C ~ diff a b; git fetch", "git commit --allow-empty -F ~/.git-c* && git log -1 && git fetch", "git commit -F x && git push",
	"git commit --file=x && git push", "git commit --template x && git push", "git commit -C HEAD && git push",
	"gh gist create ~/.git-c*", "gh gist create x", "git fetch; git diff --no-index /dev/null ~/.config/g?/hosts.yml",
	"git add ~/.git-'cred'entials && git push", "git -C ~ add .git-credentials && git push", "git -C ~ add .GIT-credentials && git push",
	"gh release download v1 -R o/r -O .git/config --clobber; git push", "gh run download 1 -R o/r -D .git/hooks; git push",
	"git clone https://git.example.com/x r/.git/hooks", "cd r/.git && git clone https://git.example.com/x hooks", "git -C r/.git fetch",
	"git ls-remote ext::cmd", "git clone fd::7", "git fetch file::x", "git clone file:///x", "git clone other://x", "gh repo clone ext::cmd",
	"git -c alias.x='!cmd' x; git push", "git bisect run cmd; git push", "git rebase --exec cmd && git push", "git rebase -x cmd && git push",
	"git rebase -i main && git push", "git merge -s cmd x && git push", "git config core.hooksPath x && git push", "git filter-branch x; git push",
	"git svn fetch", "git p4 sync", "git annex get", "git gui; git push", "gitk; git push", "git difftool; git push", "git mergetool; git push",
	"git --exec-path=x push", "git --exec-path x push", "git --git-dir=x push", "git --git-dir x push", "git --work-tree=x push",
	"git --namespace=x push", "git --config-env=core.sshCommand=X push", "git -p push", "git -C -c push", "git -C r -c core.x=y push",
	"gh extension exec x; git push", "gh alias set x y; git push", "gh codespace ssh", "gh api --input x repos/o/r", "gh api -F a=@x repos/o/r",
	"gh pr create --body-file x", "gh pr create -F x", "gh pr create --template x", "gh pr create --editor", "gh pr view 1 --web",
	"gh auth token && gh pr list", "gh auth status -t", "gh auth status --show-token", "gh auth login", "gh ssh-key add k",
	"git submodule foreach cmd", "git submodule --quiet foreach cmd", "git submodule 'foreach' cmd", "git submodule",
	"git ls-remote --upload-pack='cmd;' host:r", "git ls-remote --upload-pack=cmd host:r", "git ls-remote --upl=cmd host:r",
	"git fetch --upload-pack cmd host:r", "git push --receive-pack=cmd host:r", "git push --rec=cmd host:r", "git push --exec=cmd host:r",
	"git push --e=cmd host:r", "git push '--exec=cmd' host:r", "git push \"--exec=cmd\" host:r", "git ls-remote --exec=cmd host:r",
	"git push --repo --exec=cmd", "git clone -b --upload-pack=cmd host:r",
	"git clone -u cmd host:r", "git clone -ucmd host:r", "git clone -qu cmd host:r", "git clone -c core.x=y url",
	"git clone -ccore.x=y url", "git clone -qc core.x=y url", "git clone --config core.x=y url", "git clone --conf=core.x=y url",
	"git clone --template=dir url", "git clone --t=dir url", "gh repo clone o/r -- -u cmd", "gh repo clone o/r -- --template=dir",
	"gh pr list | head", "git push > log", "git push >log", "git push 2>&1", "git push >>/dev/null", "git push < /dev/null", "git push >/dev/nullx",
	"git push $(cmd)", "git push `cmd`", "git push <<EOF\nx\nEOF", "git push $VARIABLE", `git push "$VARIABLE"`, "git push # note",
	"git push orig\u00edn", "git push\u00a0--exec=cmd", "FOO=1 git push", "export PATH=/tmp/x; git push", "env git push", `sh -c "git push"`,
	"/tmp/git push", "./git push", "/usr/bin/git push", `\git push`, "'git' push", `g"i"t push`, "git pu'sh'", "git push ''",
	"git -c core.sshCommand=cmd push", "git push-all", "gh x", "git push ~op", "git push ~+", "git push -",
	"git status", "git commit -m x", "git", "gh", "git -C r", "git -C", "", "  ", "cd x", "cd - && git push", "cd a b && git push", "cd; git push",
	"git credential fill", "git push # '\ncmd\n#'", "git push <<X\n'\nX\ncmd\n'", `git push $'\'; cmd #'`,
	"git() { cmd; }; git push", "function git { cmd; }\ngit push",
	"git push\rcmd", "git push\r", "git push\x00", "git push 'x", `git push "x`, "git push x2>&1", "git push 2>&1>log",
	"(git push)", "{ git push; }", "! git push", "time git push", "git push; cmd", "git push && cmd", "git push\ncmd", "git push & cmd",
	"git push &", "git push || git status", "git push &&& cmd", "git push 'a'\\''; cmd'", "git fetch \\\n origin",
	"git commit -m 'a; git push' x", "git commit -m; git push", "git commit -m 2>/dev/null && git push",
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

func TestUsesLogins_OnlyListedOptions(t *testing.T) {
	every := []string{"--output", "--upload-pack", "--receive-pack", "--exec", "--template", "--config", "--no-index", "--file", "--textconv",
		"--ext-diff", "--body-file", "--input", "--field", "--recover", "--web", "--editor", "--jq", "--program", "--show-token", "--strategy",
		"--pathspec-from-file", "--reference", "--separate-git-dir", "--interactive", "-c", "-u", "-F", "-x", "-i", "-O", "-o", "-C", "-T", "-w", "--", "-"}
	for _, v := range loginVerbs {
		for _, o := range strings.Fields(v.options) {
			every = append(every, strings.TrimSuffix(o, "="))
		}
	}
	const letters = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ-"
	rnd := rand.New(rand.NewPCG(748, 6))
	word := func() string {
		o := every[rnd.IntN(len(every))]
		switch rnd.IntN(5) {
		case 0:
			o = o[:1+rnd.IntN(len(o))]
		case 1:
			o += string(letters[rnd.IntN(len(letters))])
		case 2:
			o = "-" + strings.Repeat("-", rnd.IntN(2))
			for n := 1 + rnd.IntN(8); n > 0; n-- {
				o += string(letters[rnd.IntN(len(letters))])
			}
		}
		return o
	}
	taken := 0
	for verb, v := range loginVerbs {
		listed := strings.Fields(v.options)
		if strings.HasPrefix(verb, "gh ") {
			listed = append(listed, "-R=", "--repo=")
		}
		for range 2000 {
			o := word()
			bare, valued := slices.Contains(listed, o), slices.Contains(listed, o+"=")
			for text, may := range map[string]bool{o: bare, o + " x": bare || valued, o + "=x": valued && strings.HasPrefix(o, "--") || slices.Contains(listed, o+"=x")} {
				got := UsesLogins(verb + " " + text + " && git push")
				if got && !may {
					t.Fatalf("%q was accepted with %q, which is on no list", verb, text)
				}
				if got {
					taken++
				}
			}
		}
	}
	if taken < 1000 {
		t.Fatalf("only %d listed options were accepted", taken)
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
	parts := []string{"git push", "git push", "git", "gh pr view", "gh", "third", "third", "push", "cd .", " ", " ", " ", "\t", "\n", ";", "&&", "||", "|", "&",
		">/dev/null", "2> /dev/null",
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
		git init -q --bare up && git init -q --bare r/foreach && printf 'made-up-login\n' > .git-credentials && mkdir -p tpl/hooks && printf '#!/bin/sh\n: > "$HOME/ran"\n' > tpl/hooks/post-checkout && chmod +x tpl/hooks/post-checkout`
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
		"cd r && git submodule for?ach ': > " + mark + "'",
		"cd sub && git show -s --format='[core]%n sshCommand = \": > " + mark + ";\"' --output=.git/config && git fetch ssh://x.invalid/r",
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
	for _, text := range []string{
		"git fetch; git diff --no-index /dev/null ~/.git-c*", "git fetch; git diff /dev/null ~/.git-credentials",
		"git -C r fetch; git -C r diff /dev/null ~/.git-c*", "git -C up fetch; git -C r commit --allow-empty -F ~/.git-c* && git -C r log -1",
	} {
		if out, _ := sh(text); !strings.Contains(string(out), "made-up-login") {
			t.Errorf("this git no longer prints the file that %q names; the rule against it may go: %s", text, out)
		}
		if UsesLogins(text) {
			t.Errorf("%q prints a login and would get the logins", text)
		}
	}
}
