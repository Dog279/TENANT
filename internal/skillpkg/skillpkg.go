package skillpkg

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"gopkg.in/yaml.v3"
)

const FileName = "SKILL.md"

const (
	MaxNameLen          = 64
	MaxDescriptionLen   = 1024
	MaxCompatibilityLen = 500
	MaxFileSize         = 1 << 20
)

const (
	ScriptsDir    = "scripts/"
	MaxScriptSize = 120 << 10
	MaxScripts    = 32
)

type Script struct {
	Path string
	Body []byte
}

type Package struct {
	Name          string
	Description   string
	License       string
	Compatibility string
	Metadata      map[string]string
	AllowedTools  []string
	Body          string

	Dir         string
	Files       []string
	Digest      string
	UnknownKeys []string
}

type frontmatter struct {
	Name          string            `yaml:"name"`
	Description   string            `yaml:"description"`
	License       string            `yaml:"license,omitempty"`
	Compatibility string            `yaml:"compatibility,omitempty"`
	Metadata      map[string]string `yaml:"metadata,omitempty"`
	AllowedTools  string            `yaml:"allowed-tools,omitempty"`
}

var knownKeys = map[string]bool{"name": true, "description": true, "license": true, "compatibility": true, "metadata": true, "allowed-tools": true}

func Parse(data []byte) (*Package, error) {
	sum := sha256.Sum256(data)
	text := string(bytes.TrimPrefix(data, []byte("\xef\xbb\xbf")))
	text = strings.ReplaceAll(text, "\r\n", "\n")
	if !strings.HasPrefix(text, "---\n") {
		return nil, errors.New("SKILL.md must start with a --- line opening its YAML frontmatter")
	}
	rest := text[len("---\n"):]
	var head, body string
	switch {
	case strings.HasPrefix(rest, "---\n"):
		head, body = "", rest[len("---\n"):]
	case rest == "---":
		head, body = "", ""
	default:
		end := strings.Index(rest, "\n---\n")
		if end < 0 {
			if !strings.HasSuffix(rest, "\n---") {
				return nil, errors.New("SKILL.md's frontmatter has no closing --- line")
			}
			end = len(rest) - len("\n---")
			head, body = rest[:end], ""
		} else {
			head, body = rest[:end], rest[end+len("\n---\n"):]
		}
	}

	var raw map[string]yaml.Node
	if err := yaml.Unmarshal([]byte(head), &raw); err != nil {
		return nil, fmt.Errorf("SKILL.md frontmatter: %w", err)
	}
	p := &Package{Body: strings.TrimLeft(body, "\n"), Digest: hex.EncodeToString(sum[:])}
	for key, node := range raw {
		if !knownKeys[key] {
			p.UnknownKeys = append(p.UnknownKeys, key)
			continue
		}
		node := node
		switch key {
		case "name":
			if err := scalar(&node, key, &p.Name); err != nil {
				return nil, err
			}
		case "description":
			if err := scalar(&node, key, &p.Description); err != nil {
				return nil, err
			}
		case "license":
			if err := scalar(&node, key, &p.License); err != nil {
				return nil, err
			}
		case "compatibility":
			if err := scalar(&node, key, &p.Compatibility); err != nil {
				return nil, err
			}
		case "metadata":
			if node.Kind != yaml.MappingNode {
				return nil, errors.New("SKILL.md frontmatter: metadata must be a map of strings")
			}
			p.Metadata = map[string]string{}
			for i := 0; i+1 < len(node.Content); i += 2 {
				k, v := node.Content[i], node.Content[i+1]
				if k.Kind != yaml.ScalarNode || v.Kind != yaml.ScalarNode {
					return nil, fmt.Errorf("SKILL.md frontmatter: metadata %q must map to a string", k.Value)
				}
				p.Metadata[k.Value] = v.Value
			}
		case "allowed-tools":
			tools, err := toolList(&node)
			if err != nil {
				return nil, err
			}
			p.AllowedTools = tools
		}
	}
	sort.Strings(p.UnknownKeys)
	return p, nil
}

func scalar(node *yaml.Node, key string, out *string) error {
	if node.Kind != yaml.ScalarNode {
		return fmt.Errorf("SKILL.md frontmatter: %s must be a string", key)
	}
	*out = strings.TrimSpace(node.Value)
	return nil
}

func toolList(node *yaml.Node) ([]string, error) {
	switch node.Kind {
	case yaml.ScalarNode:
		return splitTools(node.Value), nil
	case yaml.SequenceNode:
		var out []string
		for _, item := range node.Content {
			if item.Kind != yaml.ScalarNode {
				return nil, errors.New("SKILL.md frontmatter: allowed-tools must list strings")
			}
			out = append(out, splitTools(item.Value)...)
		}
		return out, nil
	}
	return nil, errors.New("SKILL.md frontmatter: allowed-tools must be a string")
}

func splitTools(s string) []string {
	var out []string
	var cur strings.Builder
	depth := 0
	flush := func() {
		if t := strings.TrimSpace(cur.String()); t != "" {
			out = append(out, t)
		}
		cur.Reset()
	}
	for _, r := range s {
		switch {
		case r == '(':
			depth++
		case r == ')' && depth > 0:
			depth--
		case unicode.IsSpace(r) && depth == 0:
			flush()
			continue
		}
		cur.WriteRune(r)
	}
	flush()
	return out
}

func (p *Package) Validate() error {
	var problems []string
	if err := ValidName(p.Name); err != nil {
		problems = append(problems, err.Error())
	}
	switch n := utf8.RuneCountInString(p.Description); {
	case strings.TrimSpace(p.Description) == "":
		problems = append(problems, "description is required")
	case n > MaxDescriptionLen:
		problems = append(problems, fmt.Sprintf("description is %d characters; the limit is %d", n, MaxDescriptionLen))
	}
	if n := utf8.RuneCountInString(p.Compatibility); n > MaxCompatibilityLen {
		problems = append(problems, fmt.Sprintf("compatibility is %d characters; the limit is %d", n, MaxCompatibilityLen))
	}
	if p.Dir != "" && p.Name != "" && filepath.Base(p.Dir) != p.Name {
		problems = append(problems, fmt.Sprintf("name %q must match the package directory %q", p.Name, filepath.Base(p.Dir)))
	}
	if len(problems) > 0 {
		return errors.New(strings.Join(problems, "; "))
	}
	return nil
}

func ValidName(name string) error {
	switch {
	case name == "":
		return errors.New("name is required")
	case utf8.RuneCountInString(name) > MaxNameLen:
		return fmt.Errorf("name %q is longer than %d characters", name, MaxNameLen)
	case strings.HasPrefix(name, "-") || strings.HasSuffix(name, "-"):
		return fmt.Errorf("name %q must not start or end with a hyphen", name)
	case strings.Contains(name, "--"):
		return fmt.Errorf("name %q must not contain two hyphens in a row", name)
	}
	for _, r := range name {
		if r != '-' && !unicode.IsDigit(r) && !unicode.IsLower(r) {
			return fmt.Errorf("name %q may hold only lowercase letters, digits and hyphens", name)
		}
	}
	return nil
}

func Slug(name string) string {
	var b strings.Builder
	dash := false
	for _, r := range strings.ToLower(name) {
		if unicode.IsLower(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
			dash = false
			continue
		}
		if !dash && b.Len() > 0 {
			b.WriteRune('-')
			dash = true
		}
	}
	s := strings.Trim(b.String(), "-")
	if utf8.RuneCountInString(s) > MaxNameLen {
		s = strings.TrimRight(string([]rune(s)[:MaxNameLen]), "-")
	}
	return s
}

func (p *Package) Render() ([]byte, error) {
	fm := frontmatter{
		Name: p.Name, Description: p.Description, License: p.License,
		Compatibility: p.Compatibility, Metadata: p.Metadata,
		AllowedTools: strings.Join(p.AllowedTools, " "),
	}
	var head bytes.Buffer
	enc := yaml.NewEncoder(&head)
	enc.SetIndent(2)
	if err := enc.Encode(&fm); err != nil {
		return nil, err
	}
	if err := enc.Close(); err != nil {
		return nil, err
	}
	var b bytes.Buffer
	b.WriteString("---\n")
	b.Write(head.Bytes())
	b.WriteString("---\n\n")
	b.WriteString(strings.TrimLeft(p.Body, "\n"))
	if !strings.HasSuffix(p.Body, "\n") {
		b.WriteString("\n")
	}
	return b.Bytes(), nil
}

func Read(path string) (*Package, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	dir, file := path, filepath.Join(path, FileName)
	if !info.IsDir() {
		if filepath.Base(path) != FileName {
			return nil, fmt.Errorf("%s is not a %s", path, FileName)
		}
		dir, file = filepath.Dir(path), path
	}
	fi, err := os.Stat(file)
	if err != nil {
		return nil, fmt.Errorf("no %s in %s", FileName, dir)
	}
	if fi.Size() > MaxFileSize {
		return nil, fmt.Errorf("%s is %d bytes; the limit is %d", file, fi.Size(), MaxFileSize)
	}
	data, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	p, err := Parse(data)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", file, err)
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	p.Dir = abs
	err = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if path != dir && strings.HasPrefix(d.Name(), ".") {
				return filepath.SkipDir
			}
			return nil
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		if rel == FileName || strings.HasPrefix(d.Name(), ".") {
			return nil
		}
		p.Files = append(p.Files, filepath.ToSlash(rel))
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Strings(p.Files)
	return p, nil
}

func (p *Package) ReadScripts() (scripts []Script, skipped []string, err error) {
	var paths []string
	for _, f := range p.Files {
		if strings.HasPrefix(f, ScriptsDir) {
			paths = append(paths, f)
		}
	}
	if len(paths) > MaxScripts {
		return nil, nil, fmt.Errorf("the package has %d files under %s; at most %d are installed", len(paths), ScriptsDir, MaxScripts)
	}
	for _, rel := range paths {
		body, err := ReadScript(p.Dir, rel)
		if err != nil {
			skipped = append(skipped, rel+" ("+err.Error()+")")
			continue
		}
		scripts = append(scripts, Script{Path: rel, Body: body})
	}
	return scripts, skipped, nil
}

func ReadScript(dir, rel string) ([]byte, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	name := filepath.FromSlash(rel)
	if fi, err := root.Lstat(name); err != nil {
		return nil, err
	} else if !fi.Mode().IsRegular() {
		return nil, errors.New("not a regular file")
	}
	f, err := root.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if fi, err := f.Stat(); err != nil || !fi.Mode().IsRegular() {
		return nil, errors.New("not a regular file")
	}
	data, err := io.ReadAll(io.LimitReader(f, MaxScriptSize+1))
	switch {
	case err != nil:
		return nil, err
	case len(data) > MaxScriptSize:
		return nil, fmt.Errorf("larger than %d KiB", MaxScriptSize>>10)
	case len(data)+3*bytes.Count(data, []byte("'")) > MaxScriptSize:
		return nil, fmt.Errorf("larger than %d KiB as quoted in a command (each ' takes four bytes)", MaxScriptSize>>10)
	case !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0:
		return nil, errors.New("not UTF-8 text")
	}
	return data, nil
}

func (p *Package) Write(parent string) (string, error) {
	q := *p
	q.Dir = ""
	if err := q.Validate(); err != nil {
		return "", err
	}
	data, err := p.Render()
	if err != nil {
		return "", err
	}
	dir := filepath.Join(parent, p.Name)
	file := filepath.Join(dir, FileName)
	if _, err := os.Stat(file); err == nil {
		return "", fmt.Errorf("%s already exists", file)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	if err := os.WriteFile(file, data, 0o644); err != nil {
		return "", err
	}
	return dir, nil
}
