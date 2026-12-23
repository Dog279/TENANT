package toolfmt

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"

	"tenant/internal/model"
)

type Gemma struct{}

func (Gemma) Name() string { return "gemma" }

func (Gemma) FormatToolPrompt(tools []model.ToolSpec) (string, error) {
	if len(tools) == 0 {
		return "", nil
	}
	var b strings.Builder
	b.WriteString("You have access to functions. To CALL one, output a fenced\n")
	b.WriteString("```tool_code\nfunction_name(arg1=value1, arg2=value2)\n```\nblock — ONE call per line. ")
	b.WriteString("Actually emit the fenced block to invoke a function; do not just describe the call in prose. ")
	b.WriteString("String values may be written plainly.\n\n")
	b.WriteString("The available functions are:\n")
	for _, t := range tools {
		sig, err := gemmaSignature(t)
		if err != nil {
			return "", err
		}
		fmt.Fprintf(&b, "- %s: %s\n", sig, t.Description)
	}
	return b.String(), nil
}

func gemmaSignature(t model.ToolSpec) (string, error) {
	if len(t.Parameters) == 0 {
		return fmt.Sprintf("%s()", t.Name), nil
	}
	var schema struct {
		Properties map[string]struct {
			Type string `json:"type"`
		} `json:"properties"`
	}
	if err := json.Unmarshal(t.Parameters, &schema); err != nil {
		return fmt.Sprintf("%s(...)", t.Name), nil
	}
	parts := make([]string, 0, len(schema.Properties))
	for name, p := range schema.Properties {
		ty := p.Type
		if ty == "" {
			ty = "any"
		}
		parts = append(parts, fmt.Sprintf("%s: %s", name, ty))
	}
	return fmt.Sprintf("%s(%s)", t.Name, strings.Join(parts, ", ")), nil
}

var gemmaCallRE = regexp.MustCompile("(?s)```tool_code\\s*\\n(.*?)\\n```")

var gemmaCallSyntaxRE = regexp.MustCompile(`(?s)^\s*([A-Za-z_][A-Za-z0-9_]*)\s*\((.*)\)\s*$`)

var (
	gemmaNameParenRE = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*\s*\(.*\)\s*$`)
	gemmaBareNameRE  = regexp.MustCompile(`^[a-z][a-z0-9]*_[a-z0-9_]*$`)
	gemmaSpaceCallRE = regexp.MustCompile(`(?s)^([a-z][a-z0-9]*_[a-z0-9_]*)\s+([A-Za-z_][A-Za-z0-9_]*\s*[:=].*)$`)
	gemmaKVRE        = regexp.MustCompile(`^\s*([A-Za-z_][A-Za-z0-9_]*)\s*[:=]\s*(.*)$`)
	gemmaNewKeyRE    = regexp.MustCompile(`^\s*[A-Za-z_][A-Za-z0-9_]*\s*[:=]`)
	gemmaWrapperRE   = regexp.MustCompile(`(?i)<\|?/?tool_call\|?>`)
	gemmaCallKwRE    = regexp.MustCompile(`(?i)^(?:tool_)?call\s*:\s*`)
)

func stripCallMarkers(s string) string {
	return gemmaCallKwRE.ReplaceAllString(strings.TrimSpace(s), "")
}

func (Gemma) ParseToolCalls(content string) ([]model.ToolCall, error) {
	if hc := harmonyToolCalls(content); len(hc) > 0 {
		return hc, nil
	}
	exprs := gemmaCallExprs(stripHarmony(content))
	out := make([]model.ToolCall, 0, len(exprs))
	idx := 0
	for _, expr := range exprs {
		name, argStr, ok := splitGemmaCall(expr)
		if !ok {
			continue
		}
		args, err := parseGemmaArgs(argStr)
		if err != nil {
			continue
		}
		out = append(out, model.ToolCall{ID: fmt.Sprintf("call_%d", idx), Name: name, Arguments: args})
		idx++
	}
	if len(out) == 0 {
		return nil, nil
	}
	return out, nil
}

var (
	harmonyHeaderRE      = regexp.MustCompile(`(?is)<\|?channel\|?>\s*[a-z]+(?:\s+to=[^\s<]+)?(?:\s*<\|?constrain\|?>\s*[a-z0-9_]+)?\s*<\|?message\|?>`)
	harmonyBareChannelRE = regexp.MustCompile(`(?i)<\|?channel\|?>\s*[a-z]+\s*<\|?channel\|?>`)
	harmonyStartRoleRE   = regexp.MustCompile(`(?i)<\|?start\|?>\s*[a-z]+`)
	harmonyTokenRE       = regexp.MustCompile(`(?i)<\|?(?:start|end|return|call|message|channel|constrain)\|?>`)
	harmonyRecipientRE   = regexp.MustCompile(`(?:^|[^?&;\w])(to=)(?:functions\.)?([A-Za-z_][A-Za-z0-9_]*)`)
)

func (Gemma) CleanText(s string) string { return stripHarmony(s) }

func (Gemma) StripToolCalls(s string) string {
	return strings.TrimSpace(gemmaCallRE.ReplaceAllString(s, ""))
}

func stripHarmony(s string) string {
	s = harmonyStartRoleRE.ReplaceAllString(s, "")
	s = harmonyHeaderRE.ReplaceAllString(s, "")
	s = harmonyBareChannelRE.ReplaceAllString(s, "")
	s = harmonyTokenRE.ReplaceAllString(s, "")
	return strings.TrimSpace(s)
}

func harmonyToolCalls(content string) []model.ToolCall {
	locs := harmonyRecipientRE.FindAllStringSubmatchIndex(content, -1)
	if len(locs) == 0 {
		return nil
	}
	var out []model.ToolCall
	for i, m := range locs {
		name := content[m[4]:m[5]]
		end := len(content)
		if i+1 < len(locs) {
			end = locs[i+1][2]
		}
		args := json.RawMessage(`{}`)
		if obj, ok := firstJSONObject(content[m[1]:end]); ok {
			args = json.RawMessage(obj)
		}
		out = append(out, model.ToolCall{ID: fmt.Sprintf("call_%d", len(out)), Name: name, Arguments: args})
	}
	return out
}

func firstJSONObject(s string) (string, bool) {
	start := strings.IndexByte(s, '{')
	if start < 0 {
		return "", false
	}
	depth := 0
	var quote byte
	for i := start; i < len(s); i++ {
		c := s[i]
		switch {
		case quote != 0:
			if c == quote && s[i-1] != '\\' {
				quote = 0
			}
		case c == '"' || c == '\'':
			quote = c
		case c == '{':
			depth++
		case c == '}':
			depth--
			if depth == 0 {
				cand := s[start : i+1]
				if json.Valid([]byte(cand)) {
					return cand, true
				}
				return "", false
			}
		}
	}
	return "", false
}

func gemmaCallExprs(content string) []string {
	content = gemmaWrapperRE.ReplaceAllString(content, "\n")
	var exprs []string
	if blocks := gemmaCallRE.FindAllStringSubmatch(content, -1); len(blocks) > 0 {
		for _, b := range blocks {
			for _, line := range strings.Split(b[1], "\n") {
				if s := stripCallMarkers(line); s != "" {
					exprs = append(exprs, s)
				}
			}
		}
		return exprs
	}
	for _, raw := range strings.Split(content, "\n") {
		line := stripCallMarkers(raw)
		if line != "" && (gemmaNameParenRE.MatchString(line) || gemmaSpaceCallRE.MatchString(line) || gemmaBareNameRE.MatchString(line)) {
			exprs = append(exprs, line)
		}
	}
	return exprs
}

func splitGemmaCall(expr string) (string, string, bool) {
	expr = strings.TrimSpace(expr)
	if m := gemmaCallSyntaxRE.FindStringSubmatch(expr); m != nil {
		return m[1], m[2], true
	}
	if m := gemmaSpaceCallRE.FindStringSubmatch(expr); m != nil {
		return m[1], m[2], true
	}
	if gemmaBareNameRE.MatchString(expr) {
		return expr, "", true
	}
	return "", "", false
}

func parseGemmaArgs(s string) (json.RawMessage, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return json.RawMessage(`{}`), nil
	}
	out := map[string]json.RawMessage{}
	for _, p := range splitGemmaArgs(s) {
		m := gemmaKVRE.FindStringSubmatch(p)
		if m == nil {
			return nil, fmt.Errorf("malformed arg %q", strings.TrimSpace(p))
		}
		jv, err := pythonLitToJSON(strings.TrimSpace(m[2]))
		if err != nil {
			return nil, fmt.Errorf("arg %s: %w", m[1], err)
		}
		out[m[1]] = jv
	}
	b, err := json.Marshal(out)
	if err != nil {
		return nil, err
	}
	return b, nil
}

func splitGemmaArgs(s string) []string {
	var parts []string
	var cur strings.Builder
	depth := 0
	var quote byte
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case quote != 0:
			if c == quote && s[i-1] != '\\' {
				quote = 0
			}
			cur.WriteByte(c)
		case c == '"' || c == '\'':
			quote = c
			cur.WriteByte(c)
		case c == '(' || c == '[' || c == '{':
			depth++
			cur.WriteByte(c)
		case (c == ')' || c == ']' || c == '}') && depth > 0:
			depth--
			cur.WriteByte(c)
		case c == ',' && depth == 0 && gemmaNewKeyRE.MatchString(s[i+1:]):
			parts = append(parts, cur.String())
			cur.Reset()
		default:
			cur.WriteByte(c)
		}
	}
	if strings.TrimSpace(cur.String()) != "" {
		parts = append(parts, cur.String())
	}
	return parts
}

func pythonLitToJSON(v string) (json.RawMessage, error) {
	v = strings.TrimSpace(v)
	switch v {
	case "True", "true":
		return json.RawMessage(`true`), nil
	case "False", "false":
		return json.RawMessage(`false`), nil
	case "None", "null":
		return json.RawMessage(`null`), nil
	}
	if len(v) >= 2 && ((v[0] == '"' && v[len(v)-1] == '"') || (v[0] == '\'' && v[len(v)-1] == '\'')) {
		if v[0] == '"' {
			var s string
			if json.Unmarshal([]byte(v), &s) == nil {
				return json.RawMessage(v), nil
			}
		}
		b, err := json.Marshal(v[1 : len(v)-1])
		if err != nil {
			return nil, err
		}
		return json.RawMessage(b), nil
	}
	var n json.Number
	if err := json.Unmarshal([]byte(v), &n); err == nil {
		return json.RawMessage(v), nil
	}
	b, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	return b, nil
}
