package osys

import (
	"regexp"
	"slices"
	"strings"
)

type loginVerb struct {
	login   bool
	most    int
	options string
}

const (
	manyWords = 64
	ghEvery   = " -R= --repo="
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
	plainWord = regexp.MustCompile(`^[A-Za-z0-9._/:@=+,~-]+$`)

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
		"git show": {false, manyWords, logOpts},
		"git diff": {false, 1, listOpts + " -p --patch --cached --staged --check --exit-code --quiet"},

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
	uses := false
	for _, text := range strings.Split(strings.NewReplacer("&&", "\n", ";", "\n").Replace(command), "\n") {
		words, plain := callWords(text)
		if !plain {
			return false
		}
		if len(words) == 0 || (words[0] == "cd" && len(words) == 2 && words[1][0] != '-') {
			continue
		}
		known, login := loginCall(words)
		if !known {
			return false
		}
		uses = uses || login
	}
	return uses
}

func callWords(text string) (words []string, plain bool) {
	raw := strings.FieldsFunc(text, func(r rune) bool { return r == ' ' || r == '\t' })
	for i := 0; i < len(raw); i++ {
		w := raw[i]
		if slices.Contains([]string{">", "1>", "2>"}, w) && i+1 < len(raw) && raw[i+1] == "/dev/null" {
			i++
			continue
		}
		if slices.Contains([]string{">/dev/null", "1>/dev/null", "2>/dev/null"}, w) {
			continue
		}
		if n := len(w); len(words) > 0 && n > 2 && (w[0] == '"' || w[0] == '\'') && w[n-1] == w[0] {
			w = w[1 : n-1]
		}
		if !plainWord.MatchString(w) || (w[0] == '~' && w != "~" && w[1] != '/') || otherTransport(w) || namesControlFile(w) {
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

func loginCall(words []string) (known, login bool) {
	program, args := words[0], words[1:]
	for program == "git" && len(args) > 0 {
		if args[0] == "--no-pager" {
			args = args[1:]
		} else if args[0] == "-C" && len(args) > 1 && args[1][0] != '-' {
			args = args[2:]
		} else {
			break
		}
	}
	for n := min(2, len(args)); n > 0; n-- {
		if v, ok := loginVerbs[program+" "+strings.Join(args[:n], " ")]; ok {
			options := v.options
			if program == "gh" {
				options += ghEvery
			}
			return listedArgs(args[n:], strings.Fields(options), v.most), v.login
		}
	}
	return false, false
}

func listedArgs(args, options []string, most int) bool {
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a[0] != '-' {
			most--
			continue
		}
		name, _, value := strings.Cut(a, "=")
		switch {
		case strings.HasSuffix(a, "="):
			return false
		case slices.Contains(options, a), value && strings.HasPrefix(a, "--") && slices.Contains(options, name+"="):
		case slices.Contains(options, a+"=") && i+1 < len(args) && args[i+1][0] != '-':
			i++
		default:
			return false
		}
	}
	return most >= 0
}
