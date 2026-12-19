package main

import (
	"os"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/mattn/go-isatty"
)

type pickOption struct {
	Label string
	Value string
	Desc  string
}

var (
	setupTitleStyle = lipgloss.NewStyle().Bold(true)
	setupSelStyle   = lipgloss.NewStyle().Foreground(lipgloss.Color("42")).Bold(true)
	setupDimStyle   = lipgloss.NewStyle().Faint(true)
)

var selectOne = selectOneTerm

func selectOneTerm(title string, opts []pickOption, cur string) string {
	if len(opts) == 0 {
		return cur
	}
	initial := 0
	for i, o := range opts {
		if o.Value == cur {
			initial = i
			break
		}
	}
	if !isatty.IsTerminal(os.Stdin.Fd()) || !isatty.IsTerminal(os.Stderr.Fd()) {
		return cur
	}
	out, err := tea.NewProgram(
		pickModel{title: title, opts: opts, cursor: initial, chosen: -1},
		tea.WithOutput(os.Stderr),
	).Run()
	if err != nil {
		return cur
	}
	res, ok := out.(pickModel)
	if !ok || res.chosen < 0 {
		return cur
	}
	return opts[res.chosen].Value
}

type pickModel struct {
	title  string
	opts   []pickOption
	cursor int
	chosen int
}

func (m pickModel) Init() tea.Cmd { return nil }

func (m pickModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	k, ok := msg.(tea.KeyMsg)
	if !ok {
		return m, nil
	}
	switch k.String() {
	case "up", "k":
		if m.cursor > 0 {
			m.cursor--
		} else {
			m.cursor = len(m.opts) - 1
		}
	case "down", "j":
		if m.cursor < len(m.opts)-1 {
			m.cursor++
		} else {
			m.cursor = 0
		}
	case "home", "g":
		m.cursor = 0
	case "end", "G":
		m.cursor = len(m.opts) - 1
	case "enter":
		m.chosen = m.cursor
		return m, tea.Quit
	case "ctrl+c", "esc", "q":
		m.chosen = -1
		return m, tea.Quit
	}
	return m, nil
}

func (m pickModel) View() string {
	var b strings.Builder
	b.WriteString(setupTitleStyle.Render(m.title) + "\n")
	for i, o := range m.opts {
		line := o.Label
		if o.Desc != "" {
			line += "  " + setupDimStyle.Render(o.Desc)
		}
		if i == m.cursor {
			b.WriteString(setupSelStyle.Render("▶ "+line) + "\n")
		} else {
			b.WriteString("  " + line + "\n")
		}
	}
	b.WriteString(setupDimStyle.Render("↑/↓ move · enter select · esc keep current"))
	return b.String()
}
