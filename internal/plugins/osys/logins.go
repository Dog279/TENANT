package osys

import (
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

type loginVerb struct {
	login   bool
	most    int
	options string
}

type loginWord struct {
	text          string
	quoted, plain bool
}

const (
	manyWords = 64
	fetchOpts = "--all --prune -p --prune-tags --tags -t --no-tags --force -f --depth= --deepen= --unshallow --jobs= -j= " +
		"--recurse-submodules --no-recurse-submodules --quiet -q --verbose -v --dry-run"
	listOpts = "--stat --shortstat --numstat --summary --name-only --name-status --color --no-color --no-ext-diff --no-textconv"
	logOpts  = listOpts + " -p --patch -s --no-patch --oneline --abbrev-commit --decorate --no-decorate"
	ghFilter = "--json= --limit= -L= --state= -s= --author= -A= --assignee= -a= --label= -l="
	ghText   = "--title= -t= --body= -b="
	ghSearch = "--json= --limit= -L= --state= --author= --assignee= --label= --owner= --language= --sort= --order="
	ghPeople = " --add-assignee= --remove-assignee= --add-label= --remove-label= --milestone= -m="
)

var (
	plainWord    = regexp.MustCompile(`^[A-Za-z0-9._/:@=+,~-]+$`)
	shortOptions = regexp.MustCompile(`^-[A-Za-z]{2,}$`)

	freeText = map[string]string{
		"git commit":       "-m --message -am",
		"git tag":          "-m --message",
		"git merge":        "-m --message",
		"git stash push":   "-m",
		"gh pr create":     "--title -t --body -b",
		"gh pr edit":       "--title -t --body -b",
		"gh pr comment":    "--body -b",
		"gh pr review":     "--body -b",
		"gh pr close":      "--comment -c",
		"gh pr reopen":     "--comment -c",
		"gh pr merge":      "--subject -t --body -b",
		"gh issue create":  "--title -t --body -b",
		"gh issue edit":    "--title -t --body -b",
		"gh issue comment": "--body -b",
		"gh issue close":   "--comment -c --reason -r",
		"gh issue reopen":  "--comment -c",
	}

	takesAttached = []string{"git pull -r", "git checkout -t", "git switch -t"}

	loginVerbs = map[string]loginVerb{
		"git clone": {true, 2, "--quiet -q --verbose -v --progress --no-checkout -n --branch= -b= --single-branch --no-single-branch " +
			"--depth= --no-tags --recurse-submodules --recursive --shallow-submodules --jobs= -j="},
		"git fetch": {true, manyWords, fetchOpts},
		"git pull": {true, manyWords, fetchOpts + " --rebase -r --no-rebase --rebase=true --rebase=false --rebase=merges " +
			"--ff --ff-only --no-ff --autostash --no-autostash --no-edit"},
		"git push": {true, manyWords, "--set-upstream -u --all --tags --follow-tags --delete -d --prune --force -f --force-with-lease " +
			"--force-if-includes --atomic --dry-run -n --porcelain --progress --quiet -q --verbose -v"},
		"git ls-remote":        {true, manyWords, "--heads --branches --tags -t --refs --symref --exit-code --quiet -q"},
		"git submodule update": {true, manyWords, "--init --recursive --remote --depth= --jobs= -j="},
		"git submodule init":   {false, manyWords, ""},
		"git submodule status": {false, manyWords, "--cached --recursive"},
		"git submodule sync":   {false, manyWords, "--recursive"},

		"git status":   {false, manyWords, "--short -s --branch -b -sb --porcelain --long --show-stash"},
		"git add":      {false, manyWords, "--all -A --update -u --intent-to-add -N --dry-run -n --verbose -v"},
		"git commit":   {false, manyWords, "--message= -m= -am= --all -a --signoff -s --amend --no-edit --allow-empty --dry-run --quiet -q --verbose -v"},
		"git checkout": {false, 1, "-b= -B= --track -t --no-track --detach --quiet -q"},
		"git switch":   {false, 1, "--create= -c= --force-create= -C= --track -t --no-track --detach -d --quiet -q"},
		"git branch": {false, manyWords, "--list -l --all -a --remotes -r --show-current --verbose -v -vv --merged --no-merged " +
			"--delete -d -D --move -m -M --set-upstream-to= -u= --unset-upstream --quiet -q"},
		"git merge":       {false, 1, "--ff --ff-only --no-ff --squash --no-commit --no-edit --message= -m= --abort --continue --quiet -q"},
		"git rebase":      {false, 1, "--onto= --autostash --no-autostash --abort --continue --skip --quiet -q"},
		"git stash":       {false, 0, "--include-untracked -u --keep-index -k --quiet -q"},
		"git stash push":  {false, manyWords, "--message= -m= --include-untracked -u --keep-index -k --staged -S --quiet -q"},
		"git stash pop":   {false, 1, "--index --quiet -q"},
		"git stash apply": {false, 1, "--index --quiet -q"},
		"git stash drop":  {false, 1, "--quiet -q"},
		"git stash list":  {false, 0, ""},
		"git tag":         {false, manyWords, "--list -l --annotate -a --message= -m= --delete -d --force -f"},
		"git log": {false, manyWords, logOpts + " --graph --all --branches --tags --remotes --merges --no-merges --first-parent --reverse --follow " +
			"--max-count= -n= -1 -2 -3 -5 -10 -20 --since= --until= --after= --before= --author= --grep="},
		"git show":      {false, manyWords, logOpts},
		"git remote":    {false, 0, "--verbose -v"},
		"git rev-parse": {false, 1, "--short --abbrev-ref --show-toplevel --verify"},
		"git diff":      {false, 1, listOpts + " -p --patch --cached --staged --check --exit-code --quiet"},

		"gh pr list":     {true, 0, ghFilter + " --base= -B= --head= -H= --draft -d --search= -S="},
		"gh pr view":     {true, 1, "--json= --comments -c"},
		"gh pr status":   {true, 0, "--json= --conflict-status -c"},
		"gh pr diff":     {true, 1, "--name-only --patch --color="},
		"gh pr checks":   {true, 1, "--json= --watch --fail-fast --required --interval= -i="},
		"gh pr checkout": {true, 1, "--branch= -b= --detach --force -f"},
		"gh pr create": {true, 0, ghText + " --fill -f --fill-first --fill-verbose --draft -d --dry-run --base= -B= --head= -H= " +
			"--label= -l= --assignee= -a= --reviewer= -r= --milestone= -m= --no-maintainer-edit"},
		"gh pr edit":    {true, 1, ghText + " --base= -B= --add-reviewer= --remove-reviewer=" + ghPeople},
		"gh pr comment": {true, 1, "--body= -b="},
		"gh pr review":  {true, 1, "--body= -b= --approve -a --comment -c --request-changes -r"},
		"gh pr ready":   {true, 1, "--undo"},
		"gh pr close":   {true, 1, "--comment= -c= --delete-branch -d"},
		"gh pr reopen":  {true, 1, "--comment= -c="},
		"gh pr merge": {true, 1, "--squash -s --merge -m --rebase -r --auto --disable-auto --delete-branch -d --match-head-commit= " +
			"--subject= -t= --body= -b="},

		"gh issue list":    {true, 0, ghFilter + " --milestone= -m= --mention= --search= -S="},
		"gh issue view":    {true, 1, "--json= --comments -c"},
		"gh issue status":  {true, 0, "--json="},
		"gh issue create":  {true, 0, ghText + " --label= -l= --assignee= -a= --milestone= -m="},
		"gh issue edit":    {true, manyWords, ghText + ghPeople},
		"gh issue comment": {true, 1, "--body= -b="},
		"gh issue close":   {true, 1, "--comment= -c= --reason= -r="},
		"gh issue reopen":  {true, 1, "--comment= -c="},

		"gh run list": {true, 0, "--json= --limit= -L= --branch= -b= --commit= -c= --event= -e= --status= -s= --user= -u= " +
			"--workflow= -w= --all -a"},
		"gh run view":      {true, 1, "--json= --log --log-failed --job= -j= --attempt= -a= --exit-status --verbose -v"},
		"gh run watch":     {true, 1, "--exit-status --compact --interval= -i="},
		"gh run rerun":     {true, 1, "--failed --job= -j= --debug -d"},
		"gh run cancel":    {true, 1, ""},
		"gh workflow list": {true, 0, "--json= --limit= -L= --all -a"},
		"gh workflow view": {true, 1, "--ref= -r= --yaml -y"},
		"gh workflow run":  {true, 1, "--ref= -r= --raw-field= -f="},

		"gh repo view":     {true, 1, "--json= --branch= -b="},
		"gh repo list":     {true, 1, "--json= --limit= -L= --language= -l= --visibility= --source --fork"},
		"gh repo clone":    {true, 2, "--no-upstream"},
		"gh release list":  {true, 0, "--json= --limit= -L= --exclude-drafts --exclude-pre-releases"},
		"gh release view":  {true, 1, "--json="},
		"gh label list":    {true, 0, "--json= --limit= -L="},
		"gh gist list":     {true, 0, "--limit= -L= --public --secret"},
		"gh gist view":     {true, 1, "--files --raw -r"},
		"gh org list":      {true, 0, "--limit= -L="},
		"gh secret list":   {true, 0, "--json="},
		"gh variable list": {true, 0, "--json="},
		"gh search prs":    {true, manyWords, ghSearch},
		"gh search issues": {true, manyWords, ghSearch},
		"gh search repos":  {true, manyWords, "--json= --limit= -L= --owner= --language= --sort= --order="},
		"gh search code":   {true, manyWords, "--json= --limit= -L= --owner= --language="},
		"gh status":        {true, 0, "--org= -o= --exclude= -e="},
		"gh auth status":   {true, 0, ""},
		"gh api":           {true, 1, "--paginate --slurp --include -i"},
	}
)

func UsesLogins(command string) bool {
	calls, ok := loginCalls(command)
	uses := false
	for _, words := range calls {
		known, login := loginCall(words)
		ok, uses = ok && known, uses || login
	}
	return ok && uses
}

func loginCalls(command string) (calls [][]loginWord, ok bool) {
	var raw []loginWord
	for rest := command + "\n"; rest != ""; {
		n := wordEnd(rest)
		switch {
		case n > 0 && (rest[0] == '"' || rest[0] == '\''):
			text, after, closed := strings.Cut(rest[1:], rest[:1])
			if !closed || wordEnd(after) != 0 || !literalText(text, rest[0]) {
				return nil, false
			}
			raw, rest = append(raw, loginWord{text: text, quoted: true}), after
		case n > 0:
			raw, rest = append(raw, loginWord{text: rest[:n]}), rest[n:]
		case rest[0] == ' ' || rest[0] == '\t':
			rest = rest[1:]
		default:
			words, plain := callWords(raw)
			if !plain {
				return nil, false
			}
			if len(words) > 0 {
				calls = append(calls, words)
			}
			raw, rest = nil, strings.TrimPrefix(rest, "&")[1:]
		}
	}
	return calls, true
}

func wordEnd(text string) int {
	for i := range len(text) {
		if strings.IndexByte(" \t\n;", text[i]) >= 0 || strings.HasPrefix(text[i:], "&&") {
			return i
		}
	}
	return len(text)
}

func literalText(text string, quote byte) bool {
	return utf8.ValidString(text) && (quote == '\'' || !strings.ContainsAny(text, "$`\\")) &&
		!strings.ContainsFunc(text, func(r rune) bool { return r != '\n' && !unicode.IsPrint(r) })
}

func callWords(raw []loginWord) (words []loginWord, plain bool) {
	for i := 0; i < len(raw); i++ {
		w := raw[i]
		if !w.quoted {
			if slices.Contains([]string{">", "1>", "2>"}, w.text) && i+1 < len(raw) && raw[i+1] == (loginWord{text: "/dev/null"}) {
				i++
				continue
			}
			if slices.Contains([]string{">/dev/null", "1>/dev/null", "2>/dev/null"}, w.text) || (w.text == "2>&1" && i == len(raw)-1) {
				continue
			}
		}
		t := w.text
		w.plain = plainWord.MatchString(t) && (t[0] != '~' || t == "~" || t[1] == '/') && !otherTransport(t) && !namesControlFile(t)
		if !w.plain && !w.quoted || w.quoted && len(words) == 0 {
			return nil, false
		}
		words = append(words, w)
	}
	return words, true
}

func otherTransport(word string) bool {
	scheme, _, found := strings.Cut(word, "://")
	return strings.Contains(word, "::") || (found && !slices.Contains([]string{"https", "http", "ssh"}, scheme))
}

func namesControlFile(word string) bool {
	parts := strings.FieldsFunc(word, func(r rune) bool { return r == '/' || r == ':' || r == '=' })
	return slices.ContainsFunc(parts, func(p string) bool {
		return strings.EqualFold(p, ".git") || strings.EqualFold(p, ".git-credentials")
	})
}

func loginCall(words []loginWord) (known, login bool) {
	var texts []string
	for _, w := range words {
		if !w.plain {
			break
		}
		texts = append(texts, w.text)
	}
	if len(texts) == 0 {
		return false, false
	}
	program, at := texts[0], 1
	if program == "cd" {
		return len(words) == 2 && len(texts) == 2 && texts[1][0] != '-', false
	}
	for program == "git" && at < len(texts) {
		if texts[at] == "--no-pager" {
			at++
		} else if texts[at] == "-C" && at+1 < len(texts) && texts[at+1][0] != '-' {
			at += 2
		} else {
			break
		}
	}
	for n := min(2, len(texts)-at); n > 0; n-- {
		verb := program + " " + strings.Join(texts[at:at+n], " ")
		if v, ok := loginVerbs[verb]; ok {
			return listedArgs(verb, v, words[at+n:]), v.login
		}
	}
	return false, false
}

func listedArgs(verb string, v loginVerb, args []loginWord) bool {
	options, free, most := strings.Fields(v.options), strings.Fields(freeText[verb]), v.most
	gh := strings.HasPrefix(verb, "gh ")
	if gh {
		options = append(options, "-R=", "--repo=")
	}
	unencrypted := func(word string) bool { return gh && strings.HasPrefix(word, "http://") }
	for i := 0; i < len(args); i++ {
		a := args[i].text
		if !args[i].plain || unencrypted(a) {
			return false
		}
		if a[0] != '-' {
			most--
			continue
		}
		name, _, value := strings.Cut(a, "=")
		switch {
		case strings.HasSuffix(a, "="):
			return false
		case slices.Contains(options, a), value && strings.HasPrefix(a, "--") && slices.Contains(options, name+"="):
		case slices.Contains(free, a) && i+1 < len(args) && args[i+1].quoted:
			i++
		case slices.Contains(options, a+"=") && i+1 < len(args) && args[i+1].plain && args[i+1].text[0] != '-' &&
			(slices.Contains(free, a) || !unencrypted(args[i+1].text)):
			i++
		case shortOptions.MatchString(a) && combined(verb, a[1:], options):
		default:
			return false
		}
	}
	return most >= 0
}

func combined(verb, letters string, options []string) bool {
	for _, l := range letters {
		o := "-" + string(l)
		if !slices.Contains(options, o) || slices.Contains(takesAttached, verb+" "+o) {
			return false
		}
	}
	return true
}
