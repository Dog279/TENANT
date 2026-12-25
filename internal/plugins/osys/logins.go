package osys

import (
	"slices"
	"strings"
)

var (
	loginVerbs = map[string][]string{
		"git": {"clone", "fetch", "lfs", "ls-remote", "pull", "push", "submodule"},
		"gh": {"api", "cache", "gist", "issue", "label", "org", "pr", "project", "release", "repo", "ruleset", "run",
			"search", "secret", "status", "variable", "workflow"},
	}
	besideLogins = []string{"add", "branch", "checkout", "commit", "diff", "log", "merge", "remote", "reset", "restore",
		"rev-parse", "show", "status", "switch", "tag"}
)

func UsesLogins(command string) bool {
	calls, plain := plainCalls(command)
	uses := false
	for _, w := range calls {
		if w[0] == "cd" && len(w) == 2 && !strings.HasPrefix(w[1], "-") {
			continue
		}
		known, login := loginCall(w[0], w[1:])
		if !known {
			return false
		}
		uses = uses || login
	}
	return plain && uses
}

func loginCall(program string, args []string) (known, login bool) {
	for program == "git" && len(args) > 0 {
		if args[0] == "--no-pager" {
			args = args[1:]
		} else if args[0] == "-C" && len(args) > 1 {
			args = args[2:]
		} else {
			break
		}
	}
	if len(args) == 0 || namesAProgram(program, args) {
		return false, false
	}
	login = slices.Contains(loginVerbs[program], args[0]) || (program == "gh" && slices.Equal(args, []string{"auth", "status"}))
	return login || (program == "git" && slices.Contains(besideLogins, args[0])), login
}

func namesAProgram(program string, args []string) bool {
	if program == "gh" {
		return slices.Contains(args, "--")
	}
	clone := slices.Contains(args, "clone")
	return slices.ContainsFunc(args, func(a string) bool {
		name, _, _ := strings.Cut(a, "=")
		short := len(name) > 1 && name[0] == '-' && name[1] != '-'
		long := func(options ...string) bool {
			return len(name) > 2 && slices.ContainsFunc(options, func(o string) bool { return strings.HasPrefix(o, name) })
		}
		return a == "foreach" || long("--exec", "--receive-pack", "--upload-pack") ||
			(clone && (long("--config", "--template") || (short && strings.ContainsAny(name, "cu"))))
	})
}

func plainCalls(c string) (calls [][]string, plain bool) {
	var words []string
	var word strings.Builder
	in, quote := false, byte(0)
	end := func(call bool) {
		if in {
			words = append(words, word.String())
		}
		word.Reset()
		in = false
		if call && len(words) > 0 {
			calls, words = append(calls, words), nil
		}
	}
	for i := 0; i < len(c); i++ {
		switch ch := c[i]; {
		case quote == '\'' && ch != '\'':
			word.WriteByte(ch)
		case quote == 0 && strings.HasPrefix(c[i:], "\\\n"):
			i++
		case ch == '$' || ch == '`' || ch == '\\':
			return nil, false
		case quote != 0 && ch == quote:
			quote = 0
		case quote != 0:
			word.WriteByte(ch)
		case ch == '\'' || ch == '"':
			quote, in = ch, true
		case ch == ' ' || ch == '\t':
			end(false)
		case strings.IndexByte(";|&\n", ch) >= 0:
			end(true)
		case !in && strings.HasPrefix(c[i:], "2>&1") && (i+4 == len(c) || strings.IndexByte(" \t;|&\n", c[i+4]) >= 0):
			i += 3
		case strings.IndexByte("(){}<>#", ch) >= 0 || ch < ' ' || ch >= 0x7f:
			return nil, false
		default:
			word.WriteByte(ch)
			in = true
		}
	}
	end(true)
	return calls, quote == 0
}
