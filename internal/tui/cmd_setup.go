package tui

import (
	"fmt"
	"strings"
	"tenant/internal/cmdreg"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
)

func slashConfigure(m *model, line string) tea.Cmd {
	_, _, arg := slashParts(line)
	if m.cfg.SkillConfig == nil && m.cfg.Secrets == nil {
		m.sysChat("/configure is not available in this session")
		return nil
	}
	arg = strings.TrimSpace(arg)
	fields := strings.Fields(arg)
	noEnable := false
	remaining := make([]string, 0, len(fields))
	for _, f := range fields {
		if f == "--no-enable" {
			noEnable = true
			continue
		}
		remaining = append(remaining, f)
	}
	if len(remaining) == 0 {
		if m.cfg.Secrets != nil {
			return m.startConfigurePicker()
		}
		if m.cfg.SkillConfig != nil {
			m.sysChat(renderSkillList(m.cfg.SkillConfig.SkillList(), m.chat.Width))
			m.sysChat("type `/configure <id>` to start an interactive walkthrough — e.g. `/configure gsuite`")
		}
		return nil
	}
	if remaining[0] == "peer" {
		m.handleConfigurePeer(remaining[1:])
		return nil
	}
	if m.cfg.SkillConfig == nil {
		m.sysChat("/configure <id> needs the skill-config surface, which isn't available in this session")
		return nil
	}
	id := remaining[0]
	rest := remaining[1:]
	if len(rest) > 0 {
		args := append([]string{id}, rest...)
		out, err := m.cfg.SkillConfig.SkillConfigure(args, noEnable)
		if err != nil {
			m.sysChat("✗ " + err.Error())
		} else {
			m.sysChat(out)
		}
		return nil
	}
	if cmd := m.startConfigure(id, noEnable); cmd != nil {
		return cmd
	}
	return nil
}

func slashSetup(m *model, line string) tea.Cmd {
	if m.cfg.Setup == nil {
		m.sysChat("/setup is not available in this session")
		return nil
	}
	m.setupTyped = m.typed
	return m.startSetupMenu()
}

func slashCancel(m *model, line string) tea.Cmd {
	if m.comp != nil {
		m.comp = nil
		m.picker = nil
		if m.setupEntry != nil {
			m.clearSetupEntry()
		}
		m.sysChat("form: cancelled — nothing sent")
		return nil
	}
	if m.secretEntry != nil {
		m.clearSecretEntry()
		m.sysChat("configuration cancelled")
		return nil
	}
	if m.setupEntry != nil {
		m.clearSetupEntry()
		m.sysChat("setup cancelled")
		return nil
	}
	if m.configureSession != nil {
		m.configureSession = nil
		m.sysChat("configuration cancelled")
		return nil
	}
	m.sysChat("nothing to cancel")
	return nil
}

type secretEntryState struct {
	credID string
	name   string
}

func (m *model) startConfigurePicker() tea.Cmd {
	items := m.cfg.Secrets.List()
	if len(items) == 0 {
		m.sysChat("configure: no configurable services available")
		return nil
	}
	labels := make([]string, len(items))
	byLabel := make(map[string]secretEntryState, len(items))
	for i, it := range items {
		status := "○ not set"
		if it.Set {
			status = "● set"
		}
		label := fmt.Sprintf("%-26s %-13s %s", it.Name, it.Category, status)
		if _, dup := byLabel[label]; dup {
			label = label + "  " + it.CredID
		}
		labels[i] = label
		byLabel[label] = secretEntryState{credID: it.CredID, name: it.Name}
	}
	m.picker = &listPicker{
		title: "Configure — pick a service to set its API key",
		hint:  "↑/↓ select · enter set key · esc cancel",
		items: labels,
		onSelect: func(choice string) tea.Cmd {
			se := byLabel[choice]
			m.secretEntry = &se
			m.ta.Blur()
			m.input.EchoMode = textinput.EchoPassword
			m.input.Reset()
			m.input.Focus()
			m.sysChat("paste the key/token for " + se.name + ", then Enter (input hidden · /cancel to abort)")
			return nil
		},
		onCancel: func() tea.Cmd {
			m.sysChat("configure cancelled")
			return nil
		},
	}
	return nil
}

func (m *model) clearSecretEntry() {
	m.secretEntry = nil
	m.input.EchoMode = textinput.EchoNormal
	m.input.Reset()
	m.input.Blur()
	m.ta.Focus()
}

func (m *model) saveSecretEntry(value string) tea.Cmd {
	se := m.secretEntry
	m.clearSecretEntry()
	if se == nil {
		return nil
	}
	value = strings.TrimSpace(value)
	if value == "" {
		m.sysChat("configure: no key entered for " + se.name + " — cancelled")
		return nil
	}
	if m.cfg.Secrets == nil {
		m.sysChat("configure: not available in this session")
		return nil
	}
	if err := m.cfg.Secrets.Set(se.credID, value); err != nil {
		m.sysChat("configure: couldn't save " + se.name + " — " + err.Error())
		return nil
	}
	m.sysChat("✓ " + se.name + " key saved to credentials.json (0600) — applied live, no restart.")
	return nil
}

type configureSessionState struct {
	skillID  string
	fields   []SkillField
	idx      int
	values   map[string]string
	noEnable bool
}

func (cs *configureSessionState) renderPrompt() string {
	if cs.idx >= len(cs.fields) {
		return ""
	}
	f := cs.fields[cs.idx]
	visibleTotal := 0
	visibleStep := 0
	for i, ff := range cs.fields {
		if ff.ShowIf != nil && !ff.ShowIf(cs.values) {
			continue
		}
		visibleTotal++
		if i == cs.idx {
			visibleStep = visibleTotal
		}
	}
	var b strings.Builder
	fmt.Fprintf(&b, "▸ Step %d of %d · %s.%s\n  %s", visibleStep, visibleTotal, cs.skillID, f.Key, f.Prompt)
	status := []string{}
	if f.Required {
		status = append(status, "REQUIRED")
	} else {
		status = append(status, "OPTIONAL — press Enter to skip")
	}
	if f.Default != "" {
		status = append(status, fmt.Sprintf("Default: %s (Enter to use)", f.Default))
	}
	if f.Secret {
		status = append(status, "Secret (stored at credentials.json, 0600)")
	}
	if len(f.Options) > 0 {
		status = append(status, fmt.Sprintf("Pick one: %s", strings.Join(f.Options, " | ")))
	}
	b.WriteString("\n  " + strings.Join(status, " · "))
	b.WriteString("\n  Type your answer below, or `/cancel` to abort")
	return b.String()
}

func (m *model) startConfigure(id string, noEnable bool) tea.Cmd {
	if m.cfg.SkillConfig == nil {
		m.sysChat("/configure is not available in this session")
		return nil
	}
	fields, err := m.cfg.SkillConfig.SkillFields(id)
	if err != nil {
		m.sysChat("✗ " + err.Error())
		return nil
	}
	if len(fields) == 0 {
		out, err := m.cfg.SkillConfig.SkillConfigure([]string{id}, noEnable)
		if err != nil {
			m.sysChat("✗ " + err.Error())
		} else {
			m.sysChat(out)
		}
		return nil
	}
	m.configureSession = &configureSessionState{
		skillID:  id,
		fields:   fields,
		values:   map[string]string{},
		noEnable: noEnable,
	}
	m.sysChat(fmt.Sprintf("Configuring %s — I'll walk you through %d step(s). Type `/cancel` at any time to stop.", id, m.visibleFieldCount(fields)))
	if hint := m.skillSetupHint(id); hint != "" {
		m.sysChat(hint)
	}
	return m.advanceConfigureSession()
}

func (m *model) visibleFieldCount(fields []SkillField) int {
	n := 0
	for _, f := range fields {
		if f.ShowIf == nil {
			n++
		}
	}
	return n
}

func (m *model) skillSetupHint(id string) string {
	if m.cfg.SkillConfig == nil {
		return ""
	}
	for _, s := range m.cfg.SkillConfig.SkillList() {
		if s.ID == id {
			return s.SetupHint
		}
	}
	return ""
}

func (m *model) advanceConfigureSession() tea.Cmd {
	cs := m.configureSession
	if cs == nil {
		return nil
	}
	for cs.idx < len(cs.fields) {
		f := cs.fields[cs.idx]
		if f.ShowIf == nil || f.ShowIf(cs.values) {
			break
		}
		cs.idx++
	}
	if cs.idx >= len(cs.fields) {
		return m.finalizeConfigureSession()
	}
	f := cs.fields[cs.idx]
	if len(f.Options) > 0 {
		items := append([]string(nil), f.Options...)
		labelToValue := map[string]string{}
		if len(f.OptionLabels) == len(f.Options) {
			items = append([]string(nil), f.OptionLabels...)
			for i, lab := range f.OptionLabels {
				labelToValue[lab] = f.Options[i]
			}
		}
		selectedIdx := 0
		for i, o := range f.Options {
			if o == f.Default {
				selectedIdx = i
				break
			}
		}
		p := &listPicker{
			title:    fmt.Sprintf("%s.%s — %s", cs.skillID, f.Key, f.Prompt),
			items:    items,
			selected: selectedIdx,
			onSelect: func(choice string) tea.Cmd {
				value := choice
				if v, ok := labelToValue[choice]; ok {
					value = v
				}
				m.handleConfigureAnswer(value)
				return m.advanceConfigureSession()
			},
			onCancel: func() tea.Cmd {
				m.sysChat("configuration cancelled")
				m.configureSession = nil
				return nil
			},
		}
		return startPickerCmd(p)
	}
	m.input.Reset()
	m.input.Focus()
	m.sysChat(cs.renderPrompt())
	return nil
}

func (m *model) handleConfigureAnswer(value string) {
	cs := m.configureSession
	if cs == nil || cs.idx >= len(cs.fields) {
		return
	}
	f := cs.fields[cs.idx]
	value = strings.TrimSpace(value)
	if value == "" && f.Default != "" {
		value = f.Default
	}
	if value == "" && f.Required {
		m.sysChat(fmt.Sprintf("⚠ %s is REQUIRED — paste a value (or `/cancel` to abort the whole flow).",
			f.Key))
		return
	}
	if value != "" {
		cs.values[f.Key] = value
	}
	if value != "" && f.NoteAfter != nil {
		note, abort := f.NoteAfter(value)
		if note != "" {
			m.sysChat(note)
		}
		if abort {
			m.sysChat("configuration cancelled — prerequisite missing")
			m.configureSession = nil
			m.input.Blur()
			m.input.Reset()
			m.ta.Focus()
			return
		}
	}
	cs.idx++
}

func (m *model) finalizeConfigureSession() tea.Cmd {
	cs := m.configureSession
	if cs == nil {
		return nil
	}
	args := []string{cs.skillID}
	for k, v := range cs.values {
		args = append(args, k+"="+v)
	}
	noEnable := cs.noEnable
	m.configureSession = nil
	m.input.Blur()
	m.input.Reset()
	m.ta.Focus()

	m.sysChat("⟳ probing…")
	cfg := m.cfg.SkillConfig
	return func() tea.Msg {
		out, err := cfg.SkillConfigure(args, noEnable)
		if err != nil {
			return sysChatMsg{text: "✗ " + err.Error()}
		}
		return sysChatMsg{text: out}
	}
}

func setupCommands() []*slashCommand {
	return []*slashCommand{
		{Names: []string{"/setup"}, Section: "model", Run: slashSetup,
			Summary: "arrow-key setup menu for provider, model, endpoint, key, embeddings, gateway",
			Task:    "pick a model, endpoint and key with the arrow keys",
			Rows:    []cmdreg.Row{{Syntax: "/setup", Desc: "arrow-key setup menu — provider, model, endpoint, key, embeddings, gateway"}}},
		{Names: []string{"/configure", "/config"}, Section: "tools", Run: slashConfigure,
			Summary: "set an API key or walk through an integration's settings",
			Rows: []cmdreg.Row{
				{Syntax: "/configure", Desc: "arrow-key key picker — set an API key for any service (providers, web search, Discord)", Section: "model"},
				{Syntax: "/configure <id>", Desc: "interactive walkthrough — asks for each field one at a time (e.g. /configure gsuite)"},
				{Syntax: "/configure <id> <args>", Desc: "one-shot with key=value (e.g. /configure gsuite auth=gcloud)"},
				{Syntax: "/configure peer <name>", Desc: "share editor — like /permissions: each item allow or deny (set <item> <mode>)", Section: "mcp"},
			}},
		{Names: []string{"/cancel"}, Section: "tools", Run: slashCancel,
			Summary: "abort an in-flight /configure or /setup session",
			Rows:    []cmdreg.Row{{Syntax: "/cancel", Desc: "abort an in-flight /configure session"}}},
	}
}
