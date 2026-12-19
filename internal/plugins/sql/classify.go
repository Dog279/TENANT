package sql

import "strings"

type Class int

const (
	ClassRead Class = iota
	ClassWrite
	ClassDDL
)

func (c Class) String() string {
	switch c {
	case ClassRead:
		return "read"
	case ClassWrite:
		return "write"
	default:
		return "ddl/destructive"
	}
}

var (
	writeKeywords = map[string]bool{
		"INSERT": true, "UPDATE": true, "DELETE": true,
		"UPSERT": true, "REPLACE": true, "MERGE": true,
	}
	readKeywords = map[string]bool{
		"SELECT": true, "EXPLAIN": true, "VALUES": true,
	}
)

func Classify(raw string) (Class, string, string) {
	s := stripComments(raw)
	s = strings.TrimSpace(s)
	s = strings.TrimRight(s, "; \t\r\n")
	if s == "" {
		return ClassDDL, "", "empty statement"
	}
	if strings.Contains(s, ";") {
		return ClassDDL, "", "multiple statements are not allowed (one statement per call)"
	}

	kw := strings.ToUpper(firstToken(s))
	switch {
	case readKeywords[kw]:
		return ClassRead, kw, ""
	case kw == "WITH":
		up := " " + strings.ToUpper(spaceTokens(s)) + " "
		for k := range writeKeywords {
			if strings.Contains(up, " "+k+" ") {
				return ClassWrite, "WITH/" + k, ""
			}
		}
		return ClassRead, "WITH", ""
	case writeKeywords[kw]:
		return ClassWrite, kw, ""
	default:
		return ClassDDL, kw, ""
	}
}

func LeavesDatabase(kw, raw string) bool {
	switch kw {
	case "ATTACH", "DETACH":
		return true
	case "VACUUM":
		up := " " + strings.ToUpper(spaceTokens(stripComments(raw))) + " "
		return strings.Contains(up, " INTO ")
	}
	return false
}

func stripComments(s string) string {
	var b strings.Builder
	var closer byte
	for i := 0; i < len(s); i++ {
		c := s[i]
		if closer != 0 {
			b.WriteByte(c)
			if c == closer {
				closer = 0
			}
			continue
		}
		switch {
		case c == '\'' || c == '"' || c == '`':
			closer = c
			b.WriteByte(c)
		case c == '[':
			closer = ']'
			b.WriteByte(c)
		case c == '-' && i+1 < len(s) && s[i+1] == '-':
			for i < len(s) && s[i] != '\n' {
				i++
			}
			b.WriteByte(' ')
		case c == '/' && i+1 < len(s) && s[i+1] == '*':
			i += 2
			for i+1 < len(s) && !(s[i] == '*' && s[i+1] == '/') {
				i++
			}
			i++
			b.WriteByte(' ')
		default:
			b.WriteByte(c)
		}
	}
	return b.String()
}

func firstToken(s string) string {
	s = strings.TrimSpace(s)
	for i := 0; i < len(s); i++ {
		if s[i] == ' ' || s[i] == '\t' || s[i] == '\n' || s[i] == '\r' || s[i] == '(' {
			return s[:i]
		}
	}
	return s
}

func spaceTokens(s string) string {
	repl := strings.NewReplacer("\n", " ", "\t", " ", "\r", " ", "(", " ", ")", " ", ",", " ")
	out := repl.Replace(s)
	for strings.Contains(out, "  ") {
		out = strings.ReplaceAll(out, "  ", " ")
	}
	return out
}
