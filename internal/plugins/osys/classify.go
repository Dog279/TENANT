package osys

import (
	"path"
	"regexp"
	"slices"
	"strings"
	"unicode"
)

type dangerPattern struct {
	re     *regexp.Regexp
	reason string
}

var dangerPatterns = []dangerPattern{
	{regexp.MustCompile(`(?i)\bremove-item\b.*-(recurse|force)`), "PowerShell Remove-Item -Recurse/-Force"},
	{regexp.MustCompile(`(?i)\b(rd|rmdir)\b.*\s/s`), "recursive directory removal (rd /s)"},
	{regexp.MustCompile(`(?i)\bdel\b.*\s/s\b`), "recursive delete (del /s)"},
	{regexp.MustCompile(`(?i)\bmkfs\b`), "filesystem creation (mkfs)"},
	{regexp.MustCompile(`(?i)\bdd\b[^;&|\n]*\bof=/dev/`), "raw disk write (dd of=/dev/…)"},
	{regexp.MustCompile(`(?i)>\s*/dev/(sd|nvme|hd|disk|rdisk)`), "writing to a raw disk device"},
	{regexp.MustCompile(`(?i)\bformat-volume\b|` + cmdStart + `format\s+[a-z]:`), "disk format"},
	{regexp.MustCompile(`(?i)\bdiskutil\s+(erase\w*|partitionDisk|zeroDisk|randomDisk|secureErase|reformat)\b`), "disk erase (diskutil)"},
	{regexp.MustCompile(`(?i)\bdiskpart\b`), "diskpart (disk partitioning)"},
	{regexp.MustCompile(`(?i)\bcipher\b.*\s/w`), "secure-wipe free space (cipher /w)"},
	{regexp.MustCompile(`(?i)` + cmdStart + `(shutdown|reboot|halt|poweroff)\b`), "power state change (shutdown/reboot)"},
	{regexp.MustCompile(`(?i)\b(stop|restart)-computer\b`), "PowerShell Stop/Restart-Computer"},
	{regexp.MustCompile(`(?i)` + cmdStart + `init\s+[06]\b`), "runlevel change (init 0/6)"},
	{regexp.MustCompile(`:\s*\(\s*\)\s*\{`), "fork bomb"},
	{regexp.MustCompile(`(?i)\b(curl|wget|iwr|invoke-webrequest)\b.*\|\s*(sudo\s+)?(sh|bash|zsh|pwsh|powershell|iex)\b`), "pipe remote content to a shell"},
	{regexp.MustCompile(`(?i)\b(sh|bash|zsh)\s+-c\s+["']?\$\(\s*(curl|wget)\b`), "run remote content in a shell"},
	{regexp.MustCompile(`(?i)\biex\b.*\b(downloadstring|invoke-webrequest|iwr)\b`), "execute downloaded content (IEX)"},
	{regexp.MustCompile(`(?i)\bchmod\s+-R\s+0*[0-7]{0,3}\s+/`), "recursive chmod on a root path"},
	{regexp.MustCompile(`(?i)\bfind\s+/(\s|$)[^;&|\n]*-delete`), "find / -delete"},
}

const cmdStart = `(?:^|[;&|(\n]\s*|\bsudo\s+)`

func Classify(command string) (dangerous bool, reason string) {
	c := strings.TrimSpace(command)
	if c == "" {
		return false, ""
	}
	for _, p := range dangerPatterns {
		if p.re.MatchString(c) {
			return true, p.reason
		}
	}
	if selfCommand(c, 0, nil) {
		return true, "tenant service/update/child/fleet (changes how Tenant itself runs, or what it may do on its fleet)"
	}
	return destructiveTarget(c)
}

func ControlsTenant(command string) bool { return selfCommand(command, 0, nil) }

var selfVerbs = map[string]bool{"service": true, "update": true, "child": true, "fleet": true}

var (
	selfLaunchers = map[string]bool{"sudo": true, "doas": true, "env": true, "nohup": true, "exec": true,
		"command": true, "time": true, "nice": true, "timeout": true, "xargs": true, "start": true,
		"start-process": true, "saps": true, ".": true,
		"!": true, "if": true, "then": true, "else": true, "elif": true, "do": true, "while": true, "until": true}
	selfShells = map[string]bool{"sh": true, "bash": true, "zsh": true, "dash": true, "ksh": true,
		"cmd": true, "powershell": true, "pwsh": true}
	selfEvals       = map[string]bool{"eval": true, "iex": true, "invoke-expression": true}
	selfAssignment  = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*=`)
	selfDuration    = regexp.MustCompile(`^[0-9]+(\.[0-9]+)?[smhd]?$`)
	lineContinued   = regexp.MustCompile("[\\\\`]\r?\n")
	selfStartValues = []string{"credential", "workingdirectory", "redirectstandarderror", "redirectstandardinput",
		"redirectstandardoutput", "verb", "windowstyle"}
)

func Runs(command string, hit func(program string, args []string) bool) bool {
	if hit == nil {
		return false
	}
	c := strings.TrimSpace(command)
	joined := lineContinued.ReplaceAllString(c, " ")
	return selfCommand(joined, 0, hit) || (joined != c && selfCommand(c, 0, hit))
}

func selfCommand(line string, depth int, hit func(program string, args []string) bool) bool {
	if depth > 8 {
		return false
	}
	for _, sh := range []bool{true, false} {
		for _, seg := range selfSegments(line, sh) {
			shWords, psWords, _, _, _ := readOnlyArgs(seg)
			words := psWords
			if sh {
				words = shWords
			}
			if words == nil {
				for _, f := range strings.Fields(seg) {
					words = append(words, strings.Trim(f, `"'`))
				}
			}
			if selfRuns(words, depth, hit) {
				return true
			}
		}
	}
	return false
}

func selfSegments(line string, sh bool) []string {
	var segs []string
	start, quote, depth := 0, byte(0), 0
	cut := func(i, n int) {
		segs = append(segs, line[start:i])
		start = i + n
	}
	for i := 0; i < len(line); i++ {
		ch := line[i]
		switch {
		case quote == '\'':
			if ch == '\'' {
				quote = 0
			}
		case (sh && ch == '\\') || (!sh && ch == '`'):
			i++
		case quote == '"':
			switch {
			case ch == '"':
				quote = 0
			case ch == '$' && i+1 < len(line) && line[i+1] == '(':
				depth++
				cut(i, 2)
				i++
			case ch == ')' && depth > 0:
				depth--
				cut(i, 1)
			case sh && ch == '`':
				cut(i, 1)
			}
		case ch == '\'' || ch == '"':
			quote = ch
		case strings.IndexByte(";&|\n\r(){}`", ch) >= 0:
			cut(i, 1)
		}
	}
	return append(segs, line[start:])
}

func selfRuns(w []string, depth int, hit func(program string, args []string) bool) bool {
	if depth > 8 {
		return false
	}
	for len(w) > 0 && (w[0] == "" || selfAssignment.MatchString(w[0])) {
		w = w[1:]
	}
	if len(w) == 0 {
		return false
	}
	name := strings.ToLower(w[0])
	name = strings.TrimSuffix(name[strings.LastIndexAny(name, `\/`)+1:], ".exe")
	rest := w[1:]
	if hit != nil && hit(name, rest) {
		return true
	}
	switch {
	case name == "tenant":
		return hit == nil && len(rest) > 0 && selfVerbs[strings.ToLower(rest[0])]
	case selfEvals[name]:
		return selfCommand(strings.Join(rest, " "), depth+1, hit)
	case selfShells[name]:
		ps := name == "powershell" || name == "pwsh"
		for i, a := range rest {
			l := strings.ToLower(a)
			flag := len(l) > 1 && (l[0] == '-' || (l[0] == '/' && (ps || name == "cmd")))
			switch {
			case name == "cmd" && (l == "/c" || l == "/k"),
				ps && flag && strings.HasPrefix("command", l[1:]),
				!ps && name != "cmd" && flag && l[1] != '-' && strings.Contains(l, "c"):
				return selfCommand(strings.Join(rest[i+1:], " "), depth+1, hit)
			case ps && flag && strings.HasPrefix("file", l[1:]):
				return false
			case name == "powershell" && !flag:
				return selfCommand(strings.Join(rest[i:], " "), depth+1, hit) ||
					(i > 0 && strings.HasPrefix(rest[i-1], "-") && selfCommand(strings.Join(rest[i+1:], " "), depth+1, hit))
			}
		}
	case selfLaunchers[name]:
		if (name == "start" || name == "start-process" || name == "saps") && selfStart(rest, hit) {
			return true
		}
		for i, a := range rest {
			if a == "-S" || a == "--split-string" {
				return selfCommand(strings.Join(rest[i+1:], " "), depth+1, hit)
			}
			if a == "" || strings.HasPrefix(a, "-") || (len(a) == 2 && a[0] == '/') || selfAssignment.MatchString(a) || selfDuration.MatchString(a) {
				continue
			}
			return selfRuns(rest[i:], depth+1, hit) ||
				(i > 0 && strings.HasPrefix(rest[i-1], "-") && selfRuns(append([]string{w[0]}, rest[i+1:]...), depth+1, hit))
		}
	}
	return false
}

func selfStart(rest []string, hit func(program string, args []string) bool) bool {
	var file, args string
	var bare, list []string
	for i := 0; i < len(rest); i++ {
		a := rest[i]
		if !strings.HasPrefix(a, "-") {
			if bare = append(bare, a); list == nil {
				list = rest[i+1:]
			}
			continue
		}
		p, v, glued := strings.Cut(a[1:], ":")
		p = strings.ToLower(p)
		if !glued && i+1 < len(rest) {
			v = rest[i+1]
		}
		switch {
		case p == "":
			continue
		case strings.HasPrefix("filepath", p) || p == "path" || p == "pspath":
			file = v
		case strings.HasPrefix("argumentlist", p) || p == "args":
			args, list = v, append([]string{v}, rest[min(i+2, len(rest)):]...)
			if glued {
				list = append([]string{v}, rest[i+1:]...)
			}
		case !slices.ContainsFunc(selfStartValues, func(s string) bool { return strings.HasPrefix(s, p) }):
			continue
		}
		if !glued {
			i++
		}
	}
	if file == "" && len(bare) > 0 {
		file, bare = bare[0], bare[1:]
	}
	if args == "" && len(bare) > 0 {
		args = bare[0]
	}
	verb, _, _ := strings.Cut(strings.Trim(strings.ToLower(args), ` '",`), ",")
	verb, _, _ = strings.Cut(strings.Trim(verb, ` '"`), " ")
	if file == "" {
		return false
	}
	if selfRuns([]string{file, verb}, 8, hit) {
		return true
	}
	words := strings.FieldsFunc(strings.Join(list, " "), func(r rune) bool { return strings.ContainsRune(", \t'\"", r) })
	return hit != nil && selfRuns(append([]string{file}, words...), 8, hit)
}

var segmentSplit = regexp.MustCompile("&&|\\|\\||[;&|\n`(]|\\$\\(")

var readOnlyWords = map[string]func(args []string) bool{
	"ls": nil, "cat": nil, "head": nil, "tail": nil, "wc": nil, "stat": nil, "grep": nil, "egrep": nil, "fgrep": nil,
	"which": nil, "pwd": nil, "echo": nil, "printenv": nil, "uname": nil, "whoami": nil, "id": nil, "df": nil,
	"du": nil, "ps": nil, "realpath": nil, "basename": nil, "dirname": nil, "type": nil, "cut": nil, "tr": nil,
	"true": nil,
	"dir":  nil, "gci": nil, "get-childitem": nil, "get-content": nil, "get-location": nil, "get-process": nil,
	"get-item": nil, "get-date": nil, "select-string": nil, "write-output": nil,

	"env":      only(envAssignment.MatchString),
	"date":     dateLooks,
	"hostname": only(func(a string) bool { return hostnameShows[a] }),
	"find": only(func(a string) bool {
		return !strings.HasPrefix(a, "-") || findLooks[a] || (len(a) > 1 && a[1] >= '0' && a[1] <= '9')
	}),
	"sort": sortLooks,
	"tree": without("oR", "output"),
	"file": without("CpzZ", "compile", "preserve-date", "uncompress", "uncompress-noreport"),
	"rg":   without("z", "pre", "hostname-bin", "search-zip"),
	"uniq": uniqLooks,
	"git":  gitLooks,
	"brew": brewLooks,
}

var pathLists = map[string]struct {
	short string
	long  []string
}{
	"file": {"f", []string{"files-from"}}, "wc": {"", []string{"files0-from"}}, "du": {"", []string{"files0-from"}},
	"sort": {"", []string{"files0-from"}}, "tree": {"", []string{"fromfile"}}, "git": {"", []string{"stdin"}},
}

var (
	envAssignment = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*=`)
	gitRemoteName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)
	uniqCount     = regexp.MustCompile(`^[0-9]+$`)
	brewName      = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9@+._-]*$`)

	brewVerbs = map[string]bool{"list": true, "info": true, "--version": true, "deps": true, "outdated": true}

	dateShows = map[string]bool{"-u": true, "--utc": true, "--universal": true, "-R": true, "--rfc-email": true,
		"--rfc-2822": true, "--iso-8601": true, "-I": true, "-Idate": true, "-Ihours": true, "-Iminutes": true,
		"-Iseconds": true, "-Ins": true}

	hostnameShows = map[string]bool{"-f": true, "-s": true, "-i": true, "-I": true, "-A": true, "-d": true,
		"--fqdn": true, "--long": true, "--short": true, "--ip-address": true, "--all-ip-addresses": true,
		"--all-fqdns": true, "--domain": true}

	findLooks = map[string]bool{
		"-name": true, "-iname": true, "-path": true, "-ipath": true, "-wholename": true, "-iwholename": true,
		"-regex": true, "-iregex": true, "-regextype": true, "-lname": true, "-ilname": true,
		"-type": true, "-xtype": true, "-size": true, "-empty": true, "-links": true, "-inum": true, "-samefile": true,
		"-perm": true, "-user": true, "-group": true, "-uid": true, "-gid": true, "-nouser": true, "-nogroup": true,
		"-readable": true, "-writable": true, "-executable": true, "-fstype": true,
		"-newer": true, "-anewer": true, "-cnewer": true, "-newermt": true, "-mtime": true, "-atime": true,
		"-ctime": true, "-mmin": true, "-amin": true, "-cmin": true, "-daystart": true, "-used": true,
		"-maxdepth": true, "-mindepth": true, "-depth": true, "-mount": true, "-xdev": true, "-prune": true,
		"-follow": true, "-noleaf": true, "-print": true, "-print0": true, "-printf": true, "-ls": true, "-quit": true,
		"-not": true, "-a": true, "-and": true, "-o": true, "-or": true, "-true": true, "-false": true,
		"-H": true, "-L": true, "-P": true, "-E": true,
	}

	gitBranchOpts = map[string]bool{
		"--list": true, "--contains": true, "--no-contains": true, "--merged": true, "--no-merged": true, "--points-at": true,
		"-a": false, "--all": false, "-r": false, "--remotes": false, "-v": false, "-vv": false, "--verbose": false,
		"-l": false, "--show-current": false, "--sort=": false, "--format=": false, "--color": false, "--color=": false,
		"--no-color": false, "--column": false, "--column=": false, "--no-column": false, "--abbrev": false,
		"--abbrev=": false, "--no-abbrev": false, "-i": false, "--ignore-case": false,
	}
)

func only(ok func(arg string) bool) func([]string) bool {
	return func(args []string) bool {
		return !slices.ContainsFunc(args, func(a string) bool { return !ok(a) })
	}
}

func without(short string, long ...string) func([]string) bool {
	return only(func(a string) bool {
		name, isLong := strings.CutPrefix(a, "--")
		if !isLong {
			return !strings.HasPrefix(a, "-") || !strings.ContainsAny(a, short)
		}
		name, _, _ = strings.Cut(name, "=")
		return name == "" || !slices.ContainsFunc(long, func(l string) bool { return strings.HasPrefix(l, name) })
	})
}

func dateLooks(args []string) bool {
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case strings.HasPrefix(a, "+"), dateShows[a], strings.HasPrefix(a, "--iso-8601="),
			strings.HasPrefix(a, "--rfc-3339="), strings.HasPrefix(a, "--reference="):
		case a == "-r" && i+1 < len(args):
			i++
		default:
			return false
		}
	}
	return true
}

func sortLooks(args []string) bool {
	return without("oT", "output", "compress-program", "temporary-directory")(
		slices.DeleteFunc(slices.Clone(args), func(a string) bool { return strings.EqualFold(a, "-Property") }))
}

func uniqLooks(args []string) bool {
	one := func(operands []string) bool {
		return len(operands) == 0 || (len(operands) == 1 && !strings.ContainsAny(operands[0], "*?["))
	}
	for i := 0; i < len(args); i++ {
		switch a := args[i]; {
		case (a == "-f" || a == "-s") && i+1 < len(args) && uniqCount.MatchString(args[i+1]):
			i++
		case a == "--":
			return one(args[i+1:])
		case a == "-" || !strings.HasPrefix(a, "-"):
			return one(args[i:])
		}
	}
	return true
}

func gitLooks(args []string) bool {
	if len(args) == 0 {
		return false
	}
	rest := args[1:]
	switch args[0] {
	case "status", "log", "diff", "show", "rev-parse", "ls-files", "blame", "describe":
		return without("", "output", "help", "show-signature", "broken")(rest) &&
			!slices.ContainsFunc(rest, func(a string) bool {
				return strings.Contains(a, "%G") || strings.Contains(strings.ToLower(a), "%(describe")
			})
	case "branch":
		option := func(a string) string {
			if i := strings.Index(a, "="); i >= 0 {
				return a[:i+1]
			}
			return a
		}
		lists := slices.ContainsFunc(rest, func(a string) bool { return gitBranchOpts[option(a)] })
		return only(func(a string) bool {
			if !strings.HasPrefix(a, "-") {
				return lists
			}
			_, known := gitBranchOpts[option(a)]
			return known && !refAtomActs(a)
		})(rest)
	case "remote":
		if len(rest) == 0 || (len(rest) == 1 && (rest[0] == "-v" || rest[0] == "--verbose")) {
			return true
		}
		names := only(func(a string) bool {
			return a == "-n" || a == "--push" || a == "--all" || gitRemoteName.MatchString(a)
		})(rest[1:])
		return names && (rest[0] == "get-url" || (rest[0] == "show" && slices.Contains(rest[1:], "-n")))
	}
	return false
}

func refAtomActs(a string) bool {
	v, ok := strings.CutPrefix(a, "--format=")
	if !ok {
		v, ok = strings.CutPrefix(a, "--sort=")
	}
	v = strings.ToLower(v)
	return ok && (strings.Contains(v, "signature") || strings.Contains(v, "describe"))
}

func brewLooks(args []string) bool {
	return len(args) > 0 && brewVerbs[args[0]] &&
		without("", "github", "fetch-HEAD", "brewfile", "eval-all", "for-each")(args[1:]) &&
		only(func(a string) bool {
			l := strings.ToLower(a)
			return strings.HasPrefix(a, "-") ||
				(brewName.MatchString(a) && !strings.HasSuffix(l, ".rb") && !strings.HasSuffix(l, ".json"))
		})(args[1:])
}

var readOnlySeps = regexp.MustCompile(`&&|\|\||\$\(|[;&|\n()]`)

func ReadOnly(command string) bool {
	c := strings.ReplaceAll(command, "\r\n", "\n")
	if !readOnlyText(c) {
		return false
	}
	type frame struct {
		cmd, prints, closed, piped bool
		n                          int
	}
	stack := []frame{{}}
	pos := 0
	for _, m := range append(readOnlySeps.FindAllStringIndex(c, -1), []int{len(c), len(c)}) {
		text, sep := c[pos:m[0]], c[m[0]:m[1]]
		pos = m[1]
		top := &stack[len(stack)-1]
		if strings.Trim(text, " \t") != "" {
			ok, prints := readOnlyCommand(text, top.piped)
			if !ok || top.closed {
				return false
			}
			top.cmd, top.prints = true, prints
			top.n++
		}
		if sep != "" && strings.HasSuffix(text, `\`) {
			return false
		}
		switch sep {
		case "(", "$(":
			if !top.cmd || !top.prints || (sep == "(" && !strings.HasSuffix(text, " ") && !strings.HasSuffix(text, "\t")) {
				return false
			}
			stack = append(stack, frame{})
		case ")":
			if len(stack) == 1 || top.n == 0 {
				return false
			}
			stack = stack[:len(stack)-1]
			stack[len(stack)-1].closed = true
		default:
			*top = frame{n: top.n, piped: sep == "|" || (sep == "\n" && top.piped && !top.cmd)}
		}
	}
	return len(stack) == 1 && stack[0].n > 0
}

func readOnlyText(c string) bool {
	if c == "" || strings.ContainsAny(c, ">{}`") || strings.Contains(c, "::") ||
		strings.Contains(c, "/dev/tcp/") || strings.Contains(c, "/dev/udp/") {
		return false
	}
	for _, r := range c {
		switch {
		case r == '\n' || r == '\t':
		case r < ' ' || r == 0x7f:
			return false
		case r > unicode.MaxASCII && !unicode.In(r, unicode.L, unicode.M, unicode.Nd):
			return false
		}
	}
	return true
}

var psWords = map[string]bool{
	"get-childitem": true, "gci": true, "dir": true, "ls": true, "get-item": true,
	"get-content": false, "cat": false, "type": false, "get-location": false, "pwd": false, "get-process": false,
	"ps": false, "get-date": false, "select-string": false, "write-output": false, "echo": false, "sort": false,
}

var psVariables = map[string]string{"-outvariable": "-outv", "-errorvariable": "-errorv",
	"-warningvariable": "-warningv", "-informationvariable": "-informationv", "-pipelinevariable": "-pi"}

func psVariable(word, a string) bool {
	p, _, _ := strings.Cut(strings.ToLower(a), ":")
	for full, least := range psVariables {
		if strings.HasPrefix(p, least) && strings.HasPrefix(full, p) {
			return true
		}
	}
	if p == "-p" && (word == "get-date" || word == "write-output" || word == "echo") {
		return true
	}
	return p == "-ov" || p == "-ev" || p == "-wv" || p == "-iv" || p == "-pv"
}

func readOnlyRedirect(text string) bool {
	for i := strings.Index(text, "<"); i >= 0; i = strings.Index(text, "<") {
		text = text[i+1:]
		var file strings.Builder
		rest := strings.TrimLeft(text, " \t")
		for j, q := 0, byte(0); j < len(rest); j++ {
			ch := rest[j]
			if q == 0 && (ch == ' ' || ch == '\t') {
				break
			}
			switch {
			case ch == q:
				q = 0
			case q == 0 && (ch == '\'' || ch == '"'):
				q = ch
			case ch == '\\' && q != '\'' && j+1 < len(rest):
				j++
				file.WriteByte(rest[j])
			default:
				file.WriteByte(ch)
			}
		}
		f := file.String()
		tilde := strings.HasPrefix(f, "~") && f != "~" && !strings.HasPrefix(f, "~/")
		if tilde || networkPath(f) || strings.Contains(f, "$") || strings.Contains(f, "/dev/tcp/") || strings.Contains(f, "/dev/udp/") {
			return true
		}
	}
	return false
}

func readOnlyVariable(text string) bool {
	quote := byte(0)
	for i := 0; i < len(text); i++ {
		switch ch := text[i]; {
		case ch == quote:
			quote = 0
		case quote == 0 && (ch == '\'' || ch == '"'):
			quote = ch
		case ch == '$' && quote != '\'':
			return true
		}
	}
	return false
}

func readOnlyCommand(text string, piped bool) (ok, prints bool) {
	text = strings.TrimLeft(text, " \t")
	word, rest := text, ""
	if i := strings.IndexAny(text, " \t"); i >= 0 {
		word, rest = text[:i], text[i:]
	}
	name := word
	if lower := strings.ToLower(word); strings.Contains(lower, "-") || lower == "gci" {
		name = lower
	}
	rule, known := readOnlyWords[name]
	sh, ps, fixed, agreed, reread := readOnlyArgs(rest)
	takesPipe, isCmdlet := psWords[name]
	printer := name == "echo" || name == "write-output"
	nonASCII := func(s string) bool {
		return strings.IndexFunc(s, func(r rune) bool { return r > unicode.MaxASCII }) >= 0
	}
	option := func(a string) bool { return strings.HasPrefix(a, "-") && nonASCII(a) }
	if !known || !agreed || (!reread && !isCmdlet) || nonASCII(word) ||
		slices.ContainsFunc(sh, option) || slices.ContainsFunc(ps, option) ||
		(!printer && readOnlyVariable(rest)) ||
		readOnlyReach(name, sh) || readOnlyReach(name, ps) || readOnlyRedirect(rest) {
		return false, false
	}
	setsVariable := func(a string) bool { return psVariable(name, a) }
	if (piped && takesPipe) ||
		(isCmdlet && (slices.ContainsFunc(sh, setsVariable) || slices.ContainsFunc(ps, setsVariable))) {
		return false, false
	}
	if rule == nil {
		return true, printer
	}
	return fixed && rule(sh) && rule(ps), false
}

func pathsIn(a string) []string {
	ps := []string{a}
	if strings.HasPrefix(a, "-") {
		if i := strings.IndexFunc(a[1:], func(r rune) bool {
			return r != '-' && (r < '0' || r > '9') && (r < 'A' || r > 'Z') && (r < 'a' || r > 'z')
		}); i >= 0 {
			v := a[1+i:]
			ps = append(ps, v, strings.TrimPrefix(v, ":"))
		}
	}
	for i, ch := range a {
		if ch == '=' || ch == ',' {
			ps = append(ps, a[i+1:])
		}
	}
	return ps
}

var uncHost = regexp.MustCompile(`^(?:[\\/]{2,}|[\\/]\?\?[\\/])[^\\/\s]+([\\/])?`)

func networkPath(a string) bool {
	return slices.ContainsFunc(pathsIn(a), func(p string) bool { return uncHost.MatchString(p) || netMount(p) })
}

func netMount(a string) bool {
	p := strings.ToLower(a)
	comps := strings.Split(p, "/")
	abs := comps[0] == ""
	if strings.HasPrefix(p, "~") {
		if slices.Contains(comps, "..") {
			return true
		}
		comps = comps[1:]
	}
	may := func(c, name string) bool {
		if c == name {
			return true
		}
		if !strings.ContainsAny(c, "*?[") || (name[0] == '.' && c[0] != '.') {
			return false
		}
		ok, err := path.Match(c, name)
		return ok || err != nil || strings.Contains(c, "[")
	}
	type at struct{ h, low int }
	states := map[at]bool{{}: true}
	for _, c := range comps {
		next := map[at]bool{}
		for s := range states {
			if c == "" || may(c, ".") {
				next[s] = true
			}
			if may(c, "..") {
				up := s.h
				if !abs || up > 0 {
					up--
				}
				next[at{up, min(s.low, up)}] = true
			}
			if c != "" && c != "." && c != ".." {
				if s.h == s.low && (abs || s.low < 0) && may(c, "net") {
					return true
				}
				next[at{s.h + 1, s.low}] = true
			}
		}
		if states = next; len(states) > 1024 {
			return true
		}
	}
	return false
}

func readOnlyReach(word string, args []string) bool {
	if l, ok := pathLists[word]; ok && !without(l.short, l.long...)(args) {
		return true
	}
	grep := word == "grep" || word == "egrep" || word == "fgrep" || word == "rg"
	byOption := grep && slices.ContainsFunc(args, func(a string) bool {
		long, isLong := strings.CutPrefix(a, "--")
		long, _, _ = strings.Cut(long, "=")
		return (word == "rg" && a == "--files") || (!isLong && len(a) > 1 && a[0] == '-' && strings.ContainsAny(a, "ef")) ||
			(isLong && long != "" && (strings.HasPrefix("regexp", long) || strings.HasPrefix("file", long)))
	})
	pattern := grep && !byOption
	file := false
	seen := false
	for _, a := range args {
		operand := !strings.HasPrefix(a, "-")
		if strings.Contains(strings.ToLower(a), "wsman:") {
			return true
		}
		for _, p := range pathsIn(a) {
			if m := uncHost.FindStringSubmatchIndex(p); netMount(p) || (m != nil && (m[2] >= 0 || !pattern || !operand || file)) {
				return true
			}
		}
		long, isLong := strings.CutPrefix(a, "--")
		seen = seen || operand
		if byOption {
			pattern = !seen && ((!isLong && !operand && strings.HasSuffix(a, "e") && !strings.Contains(a, "f")) ||
				(isLong && long != "" && strings.HasPrefix("regexp", long)))
		} else {
			pattern = pattern && !operand
		}
		file = pattern && ((!isLong && !operand && strings.HasSuffix(a, "f")) ||
			(isLong && long != "" && (strings.HasPrefix("file", long) || strings.HasPrefix("ignore-file", long) ||
				strings.HasPrefix("exclude-from", long))))
		if word == "ps" || word == "get-process" {
			p, _, _ := strings.Cut(strings.ToLower(a), ":")
			if p == "-cn" || (len(p) > 1 && strings.HasPrefix("-computername", p)) {
				return true
			}
		}
	}
	return false
}

func readOnlyArgs(s string) (sh, ps []string, fixed, agreed, reread bool) {
	var a, p strings.Builder
	fixed, agreed, reread = true, true, true
	quote, in := byte(0), false
	started := false
	commas := 0
	put := func(ch byte) {
		a.WriteByte(ch)
		p.WriteByte(ch)
		commas = 0
	}
	end := func() {
		if in {
			v := p.String()[:p.Len()-commas]
			if v == "--%" || strings.HasPrefix(v, "@") || strings.HasPrefix(a.String(), "@") {
				fixed, agreed = false, false
			}
			sh = append(sh, a.String())
			if v != "" {
				ps = append(ps, v)
			}
		}
		a.Reset()
		p.Reset()
		in, commas = false, 0
	}
	for i := 0; i < len(s); i++ {
		ch, next := s[i], byte(0)
		if i+1 < len(s) {
			next = s[i+1]
		}
		switch {
		case quote != 0 && ch == quote:
			ends := next == 0 || next == ' ' || next == '\t'
			fixed = fixed && ends && s[i-1] != '\\'
			agreed = agreed && (ends || !started)
			agreed = agreed && next != quote
			reread = reread && s[i-1] != '\\'
			quote = 0
		case quote == '"' && ch == '\\' && next == '"':
			return nil, nil, false, false, false
		case quote != 0:
			fixed = fixed && ch != '\'' && ch != '"' && (ch != '$' || quote == '\'')
			reread = reread && ch != '\'' && ch != '"'
			put(ch)
		case ch == '\'' || ch == '"':
			quote, started, in = ch, !in, true
		case ch == ' ' || ch == '\t':
			end()
		case ch == '\\':
			if next == '\'' || next == '"' {
				return nil, nil, false, false, false
			}
			fixed = fixed && a.Len() > 0 && next != 0 && next != ' ' && next != '\t'
			if next == '\\' {
				a.WriteByte('\\')
				p.WriteByte('\\')
				i++
			}
			p.WriteByte('\\')
			in, commas = true, 0
		case ch == ',':
			fixed = fixed && next != ','
			a.WriteByte(ch)
			if p.Len() > 0 {
				p.WriteByte(ch)
				commas++
			}
			in = true
		default:
			switch ch {
			case '$', '<', '*', '?', '[':
				fixed = false
			case '#':
				fixed = fixed && in
			case '.':
				fixed = fixed && (a.Len() == 0 || a.String()[0] != '-' || strings.HasPrefix(a.String(), "--"))
			}
			put(ch)
			in = true
		}
	}
	if quote != 0 {
		return nil, nil, false, false, false
	}
	end()
	return sh, ps, fixed, agreed, reread
}

func destructiveTarget(c string) (bool, string) {
	for _, seg := range segmentSplit.Split(c, -1) {
		f := strings.Fields(seg)
		for len(f) > 0 && (f[0] == "sudo" || f[0] == "command" || f[0] == "exec" || strings.Contains(f[0], "=")) {
			f = f[1:]
		}
		if len(f) == 0 {
			continue
		}
		name := f[0][strings.LastIndex(f[0], "/")+1:]
		if name != "rm" && name != "chmod" && name != "chown" {
			continue
		}
		recursive := false
		var targets []string
		for _, a := range f[1:] {
			switch {
			case a == "--recursive":
				recursive = true
			case strings.HasPrefix(a, "-") && !strings.HasPrefix(a, "--"):
				recursive = recursive || strings.ContainsAny(a, "rR")
			default:
				targets = append(targets, a)
			}
		}
		if !recursive {
			continue
		}
		for _, t := range targets {
			if catastrophicPath(t) {
				if name == "rm" {
					return true, "recursive delete of " + t
				}
				return true, "recursive " + name + " of " + t
			}
		}
	}
	return false, ""
}

func catastrophicPath(p string) bool {
	p = strings.Trim(p, `"'`)
	p = strings.TrimSuffix(strings.TrimSuffix(p, "/*"), "/")
	switch p {
	case "", "~", "$HOME", "${HOME}", ".", "..", "*":
		return true
	}
	for _, home := range []string{"~/", "$HOME/", "${HOME}/"} {
		if rest, ok := strings.CutPrefix(p, home); ok {
			return !strings.Contains(rest, "/")
		}
	}
	if rest, ok := strings.CutPrefix(p, "/"); ok {
		parts := strings.Split(rest, "/")
		if len(parts) == 1 {
			return true
		}
		return (parts[0] == "Users" || parts[0] == "home") && len(parts) <= 3
	}
	return false
}
