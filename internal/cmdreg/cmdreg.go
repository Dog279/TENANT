package cmdreg

import (
	"fmt"
	"reflect"
	"strings"
	"unicode/utf8"
)

type Row struct {
	Syntax  string
	Desc    string
	Section string
}

type Section struct {
	ID      string
	Title   string
	Tagline string
	Aliases []string
	Keys    []Row
}

type Command[H any] struct {
	Names   []string
	Section string
	Summary string
	Rows    []Row
	Task    string
	Sub     []string
	Flags   []string
	Run     H
}

type Registry[H any] struct {
	sections []Section
	cmds     []*Command[H]
	byName   map[string]*Command[H]
}

func New[H any](sections []Section, cmds []*Command[H]) (*Registry[H], error) {
	r := &Registry[H]{sections: sections, byName: map[string]*Command[H]{}}
	known := map[string]bool{}
	for _, s := range sections {
		if s.ID == "" || known[s.ID] {
			return nil, fmt.Errorf("cmdreg: section %q is empty or listed twice", s.ID)
		}
		known[s.ID] = true
	}
	for _, c := range cmds {
		if len(c.Names) == 0 {
			return nil, fmt.Errorf("cmdreg: a command has no name")
		}
		if c.Summary == "" {
			return nil, fmt.Errorf("cmdreg: %s has no summary", c.Names[0])
		}
		if !known[c.Section] {
			return nil, fmt.Errorf("cmdreg: %s names unknown section %q", c.Names[0], c.Section)
		}
		if v := reflect.ValueOf(any(c.Run)); !v.IsValid() || (v.Kind() == reflect.Func && v.IsNil()) {
			return nil, fmt.Errorf("cmdreg: %s has no handler", c.Names[0])
		}
		for _, row := range c.Rows {
			if row.Section != "" && !known[row.Section] {
				return nil, fmt.Errorf("cmdreg: a row of %s names unknown section %q", c.Names[0], row.Section)
			}
		}
		for _, n := range c.Names {
			key := strings.ToLower(n)
			if other, dup := r.byName[key]; dup {
				return nil, fmt.Errorf("cmdreg: %s is a name of both %s and %s", n, other.Names[0], c.Names[0])
			}
			r.byName[key] = c
		}
		r.cmds = append(r.cmds, c)
	}
	return r, nil
}

func MustNew[H any](sections []Section, cmds []*Command[H]) *Registry[H] {
	r, err := New(sections, cmds)
	if err != nil {
		panic(err)
	}
	return r
}

func (r *Registry[H]) Lookup(name string) *Command[H] {
	return r.byName[strings.ToLower(name)]
}

func (r *Registry[H]) Commands() []*Command[H] { return r.cmds }

func (r *Registry[H]) Sections() []Section { return r.sections }

func (r *Registry[H]) Section(id string) (Section, bool) {
	id = strings.ToLower(strings.TrimSpace(id))
	for _, s := range r.sections {
		if s.ID == id {
			return s, true
		}
		for _, a := range s.Aliases {
			if a == id {
				return s, true
			}
		}
	}
	return Section{}, false
}

func (r *Registry[H]) Rows(sectionID string) []Row {
	var out []Row
	for _, c := range r.cmds {
		for _, row := range c.HelpRows() {
			sec := row.Section
			if sec == "" {
				sec = c.Section
			}
			if sec == sectionID {
				out = append(out, row)
			}
		}
	}
	for _, s := range r.sections {
		if s.ID == sectionID {
			out = append(out, s.Keys...)
		}
	}
	return out
}

func (r *Registry[H]) Tasks() []*Command[H] {
	var out []*Command[H]
	for _, c := range r.cmds {
		if c.Task != "" {
			out = append(out, c)
		}
	}
	return out
}

func (c *Command[H]) HelpRows() []Row {
	if len(c.Rows) > 0 {
		return c.Rows
	}
	return []Row{{Syntax: c.Names[0], Desc: c.Summary}}
}

func Table(rows []Row, indent string, width int) string {
	var b strings.Builder
	for _, row := range rows {
		gap := width - utf8.RuneCountInString(row.Syntax)
		if gap < 2 {
			gap = 2
		}
		b.WriteString(indent + row.Syntax + strings.Repeat(" ", gap) + row.Desc + "\n")
	}
	return b.String()
}
