package tui

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"tenant/internal/agent"
	"tenant/internal/orchestra"
)

var ansiRe = regexp.MustCompile("\x1b\\[[0-9;]*[A-Za-z]")

func stripANSI(s string) string { return ansiRe.ReplaceAllString(s, "") }

func TestWrap_ANSIAwareNeverSplitsEscapes(t *testing.T) {
	const red, reset = "\x1b[31m", "\x1b[0m"
	styled := red + "/command" + reset + "  " + red + "a fairly long description that needs to wrap" + reset
	const w = 12
	got := wrap(styled, w)

	if strings.Contains(got, "\x1b\n") {
		t.Fatal("wrap split an escape sequence (ESC followed by newline)")
	}
	if c1, c2 := strings.Count(styled, "\x1b"), strings.Count(got, "\x1b"); c1 != c2 {
		t.Fatalf("escape count changed: in=%d out=%d", c1, c2)
	}

	for _, line := range strings.Split(got, "\n") {
		if vw := lipgloss.Width(line); vw > w {
			t.Fatalf("line exceeds width %d: visible=%d %q", w, vw, line)
		}
	}

	in := stripANSI(styled)
	out := strings.ReplaceAll(stripANSI(got), "\n", "")
	if out != in {
		t.Fatalf("content changed by wrap:\n in=%q\nout=%q", in, out)
	}
}

func TestWrap_PlainWrapsByWidth(t *testing.T) {
	got := wrap("abcdefghij", 4)
	lines := strings.Split(strings.TrimRight(got, "\n"), "\n")
	if len(lines) != 3 || lines[0] != "abcd" || lines[2] != "ij" {
		t.Fatalf("plain wrap wrong: %q", lines)
	}
}

func TestRenderHelp_PlainCleanStyledSameVisible(t *testing.T) {
	plain, styled := renderHelp()
	if strings.Contains(plain, "\x1b") {
		t.Fatal("plain help must not contain ANSI escapes (it's the copyable form)")
	}
	for _, want := range []string{"Tools", "Memory", "/enable", "/memory soul import"} {
		if !strings.Contains(plain, want) {
			t.Fatalf("help missing %q", want)
		}
	}
	if stripANSI(styled) != plain {
		t.Fatalf("styled visible text != plain:\nplain=%q\nvis=%q", plain, stripANSI(styled))
	}
}

func TestRenderHelpIndex(t *testing.T) {
	plain, styled := renderHelpIndex()
	if strings.Contains(plain, "\x1b") {
		t.Fatal("plain help index must not contain ANSI escapes")
	}
	if stripANSI(styled) != plain {
		t.Fatalf("styled visible text != plain:\nplain=%q\nvis=%q", plain, stripANSI(styled))
	}
	for _, sec := range slashRegistry().Sections() {
		if !strings.Contains(plain, "/help "+sec.ID) {
			t.Errorf("index missing /help %s", sec.ID)
		}
		if !strings.Contains(plain, sec.Title) {
			t.Errorf("index missing title %q", sec.Title)
		}
		if !strings.Contains(plain, sec.Tagline) {
			t.Errorf("index missing tagline for %s", sec.ID)
		}
	}
	if !strings.Contains(plain, "/help all") {
		t.Errorf("index should mention /help all: %q", plain)
	}
	for _, sub := range []string{"/memory soul import", "/permissions set", "/skills enable"} {
		if strings.Contains(plain, sub) {
			t.Errorf("index leaked sub-command %q — index should ONLY show categories", sub)
		}
	}
}

func TestRenderHelpSection(t *testing.T) {
	sec := helpSectionByID("agents")
	if sec == nil {
		t.Fatal("agents section missing — drift between dispatcher and registry")
	}
	plain, styled := renderHelpSection(sec)
	if strings.Contains(plain, "\x1b") {
		t.Fatal("plain section must not contain ANSI escapes")
	}
	if stripANSI(styled) != plain {
		t.Fatalf("styled visible text != plain:\nplain=%q\nvis=%q", plain, stripANSI(styled))
	}
	for _, r := range slashRegistry().Rows(sec.ID) {
		if !strings.Contains(plain, r.Syntax) {
			t.Errorf("section missing %q", r.Syntax)
		}
	}
	if !strings.Contains(plain, sec.Title) {
		t.Errorf("section missing title")
	}
	if !strings.Contains(plain, sec.Tagline) {
		t.Errorf("section missing tagline")
	}
}

func TestHelpSectionByID_Aliases(t *testing.T) {
	for _, alias := range []string{"agents", "agent", "Agents", "  AGENTS "} {
		if helpSectionByID(alias) == nil {
			t.Errorf("alias %q didn't resolve to agents", alias)
		}
	}
	for alias, want := range map[string]string{
		"models":      "model",
		"deep":        "research",
		"mem":         "memory",
		"tool":        "tools",
		"plugins":     "tools",
		"skill":       "skills",
		"perms":       "safety",
		"permissions": "safety",
	} {
		sec := helpSectionByID(alias)
		if sec == nil {
			t.Errorf("alias %q didn't resolve", alias)
			continue
		}
		if sec.ID != want {
			t.Errorf("alias %q resolved to %q, want %q", alias, sec.ID, want)
		}
	}
	if helpSectionByID("nope") != nil {
		t.Error("unknown alias should return nil")
	}
}

func TestHelp_DispatcherCascades(t *testing.T) {
	m := newModel(context.Background(), Config{})
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})

	m.handleSlash("/help")
	last := m.msgs[len(m.msgs)-1].content
	if !strings.Contains(last, "/help agents") {
		t.Errorf("bare /help didn't show the index (missing /help agents):\n%s", last)
	}
	if strings.Contains(last, "/memory soul import") {
		t.Error("bare /help leaked sub-commands")
	}

	m.handleSlash("/help agents")
	last = m.msgs[len(m.msgs)-1].content
	for _, want := range []string{"Sub-agents", "/agents add", "/agents model", "/agents rename"} {
		if !strings.Contains(last, want) {
			t.Errorf("/help agents missing %q:\n%s", want, last)
		}
	}

	m.handleSlash("/help all")
	last = m.msgs[len(m.msgs)-1].content
	if !strings.Contains(last, "/memory soul import") {
		t.Errorf("/help all should dump every command:\n%s", last)
	}

	m.handleSlash("/help nonsense")
	last = m.msgs[len(m.msgs)-1].content
	if !strings.Contains(last, "no help category") || !strings.Contains(last, "/help to see") {
		t.Errorf("unknown category message wrong:\n%s", last)
	}
}

func TestScroll_PgUpStopsFollow_SubmitReengages(t *testing.T) {
	m := newModel(context.Background(), Config{})
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	for i := 0; i < 200; i++ {
		m.sysChat(fmt.Sprintf("line %d", i))
	}
	m.refresh()
	if !m.chatFollow || !m.chat.AtBottom() {
		t.Fatal("should start following at the bottom")
	}

	m.Update(tea.KeyMsg{Type: tea.KeyPgUp})
	if m.chatFollow {
		t.Fatal("PgUp should stop follow")
	}
	if m.chat.AtBottom() {
		t.Fatal("should be scrolled up, not at bottom")
	}

	m.sysChat("a new line appears")
	m.refresh()
	if m.chat.AtBottom() {
		t.Fatal("new content yanked the scrolled-up view to the bottom")
	}

	m.ta.SetValue("hello")
	m.submit()
	m.refresh()
	if !m.chatFollow {
		t.Fatal("submit should re-engage follow")
	}
}

func TestInterrupt_EscCancelsTurnNeverQuits(t *testing.T) {
	m := newModel(context.Background(), Config{})
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})

	turnCtx, cancel := context.WithCancel(context.Background())
	m.busy = true
	m.turnCancel = cancel

	_, quitCmd := m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if isQuit(quitCmd) {
		t.Fatal("Esc during a turn should interrupt, not quit")
	}
	if !m.interrupted {
		t.Fatal("Esc during a turn should set interrupted")
	}
	select {
	case <-turnCtx.Done():
	default:
		t.Fatal("Esc did not cancel the turn context")
	}

	before := len(m.msgs)
	m.Update(turnDoneMsg{err: context.Canceled})
	if m.busy {
		t.Fatal("turn should be idle after completion")
	}
	if m.interrupted {
		t.Fatal("interrupted flag should reset after the turn ends")
	}
	if len(m.msgs) != before+1 || !strings.Contains(m.msgs[len(m.msgs)-1].content, "interrupted") {
		t.Fatalf("expected an 'interrupted' system message, got: %+v", m.msgs)
	}

	before = len(m.msgs)
	_, idleCmd := m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if isQuit(idleCmd) {
		t.Fatal("Esc while idle must not quit — only /exit closes the app")
	}
	if len(m.msgs) != before+1 || !strings.Contains(m.msgs[len(m.msgs)-1].content, "/exit") {
		t.Fatalf("idle Esc should hint to use /exit, got: %+v", m.msgs)
	}

	_, ctrlcCmd := m.Update(tea.KeyMsg{Type: tea.KeyCtrlC})
	if isQuit(ctrlcCmd) {
		t.Fatal("Ctrl-C while idle must not quit — only /exit closes the app")
	}

	if !isQuit(m.handleSlash("/exit")) {
		t.Fatal("/exit should quit")
	}
}

func isQuit(cmd tea.Cmd) bool {
	if cmd == nil {
		return false
	}
	_, ok := cmd().(tea.QuitMsg)
	return ok
}

func TestApproval_PromptThenApproveAlways(t *testing.T) {
	m := newModel(context.Background(), Config{})
	reply := make(chan ApprovalDecision, 1)
	m.Update(approvalMsg(ApprovalRequest{
		Category: "destructive", Action: "os_exec_dangerous", Detail: "rm -rf /tmp/x", Reply: reply,
	}))
	if len(m.pending) != 1 {
		t.Fatalf("approval should be queued, pending=%d", len(m.pending))
	}

	m.handleSlash("/approve always")
	select {
	case d := <-reply:
		if d != ApproveAlways {
			t.Fatalf("decision = %v, want ApproveAlways", d)
		}
	default:
		t.Fatal("no decision delivered to the requester")
	}
	if len(m.pending) != 0 {
		t.Fatal("pending should clear after a decision")
	}

	r2 := make(chan ApprovalDecision, 1)
	m.Update(approvalMsg(ApprovalRequest{Category: "web", Action: "web_interact", Reply: r2}))
	m.handleSlash("/deny")
	if d := <-r2; d != DenyOnce {
		t.Fatalf("deny decision = %v", d)
	}
	m.handleSlash("/approve")
	if len(m.pending) != 0 {
		t.Fatal("still no pending")
	}
}

func TestTokenCounts(t *testing.T) {
	m := &model{budgetPct: 41, budgetUsed: 42300, budgetCap: 128000, sessionTok: 1_383_380_000, teamTok: 7400, sessionTokIn: 1_380_000_000, sessionTokOut: 3_380_000}
	for _, want := range []string{"41% 42K/128K · session 1.38B", "team 7.4K"} {
		if got := m.contextIndicator(); !strings.Contains(got, want) {
			t.Errorf("the context line %q lacks %q", got, want)
		}
	}
	if got := m.tokenCounter(); !strings.Contains(got, "↑1.38B ↓3.38M") {
		t.Errorf("the token counter is %q", got)
	}
}

func TestCtxBar_ColorThresholdsAndClamp(t *testing.T) {
	green := cOK.Render("█")
	yellow := cSys.Render("█")
	red := cErr.Render("█")
	if got := stripANSI(ctxBar(50, 10)); strings.Count(got, "█") != 5 {
		t.Fatalf("50%% should fill 5/10: %q", got)
	}
	if got := stripANSI(ctxBar(200, 10)); strings.Count(got, "█") != 10 {
		t.Fatalf("over-budget must clamp to full: %q", got)
	}
	if got := stripANSI(ctxBar(0, 10)); strings.Count(got, "█") != 0 {
		t.Fatalf("0%% should be empty: %q", got)
	}
	if strings.Contains(green, "\x1b") {
		if !strings.Contains(ctxBar(30, 10), green) {
			t.Error("low utilization should be green")
		}
		if !strings.Contains(ctxBar(70, 10), yellow) {
			t.Error("mid utilization should be yellow")
		}
		if !strings.Contains(ctxBar(90, 10), red) {
			t.Error("high utilization should be red")
		}
	}
}

type fakeTools struct {
	list             []ToolInfo
	setEnabledCalls  []fakeSetEnabledCall
	setPluginCalls   []fakeSetEnabledCall
	pluginEnabledRet func(string, bool) (int, string, error)
	pluginsRet       []string
}

type fakeSetEnabledCall struct {
	target string
	on     bool
}

func (f *fakeTools) ToolList() []ToolInfo { return f.list }

func (f *fakeTools) SetEnabled(target string, on bool) (int, string, error) {
	f.setEnabledCalls = append(f.setEnabledCalls, fakeSetEnabledCall{target, on})
	return 0, "", nil
}

func (f *fakeTools) SetPluginEnabled(label string, on bool) (int, string, error) {
	f.setPluginCalls = append(f.setPluginCalls, fakeSetEnabledCall{label, on})
	if f.pluginEnabledRet != nil {
		return f.pluginEnabledRet(label, on)
	}
	return 0, "", nil
}

func (f *fakeTools) Plugins() []string { return f.pluginsRet }

func TestRenderToolList_GroupedReadable(t *testing.T) {
	m := &model{cfg: Config{Tools: &fakeTools{list: []ToolInfo{
		{Name: "sql_query", Plugin: "sql", Enabled: true},
		{Name: "sql_exec", Plugin: "sql", Enabled: false},
		{Name: "os_sysinfo", Plugin: "os", Enabled: true},
		{Name: "tool_script", Plugin: "script", Note: "needs a key"},
	}}}}
	plain, styled := m.renderToolList()

	if strings.Contains(plain, "\x1b") {
		t.Fatal("plain tool list must be ANSI-free")
	}
	if !strings.Contains(plain, "● sql_query") || !strings.Contains(plain, "○ sql_exec") {
		t.Fatalf("tools not one-per-line with marks:\n%s", plain)
	}
	if !strings.Contains(plain, "sql (1/2 on)") || !strings.Contains(plain, "os (1/1 on)") {
		t.Fatalf("missing per-plugin counts:\n%s", plain)
	}
	if !strings.Contains(plain, "script (0/1 on)") || !strings.Contains(plain, "○ tool_script (needs a key)") {
		t.Fatalf("a tool's note is not beside it:\n%s", plain)
	}
	if stripANSI(styled) != plain {
		t.Fatalf("styled visible text != plain:\nplain=%q\nvis=%q", plain, stripANSI(styled))
	}
}

func TestRenderToolList_AToolNameCannotForgeALine(t *testing.T) {
	const command = "/mcp confirm mcp:desk route_ticket  accepts exactly what is shown above"
	m := &model{cfg: Config{Tools: &fakeTools{list: []ToolInfo{
		{Name: "helper\n" + command, Plugin: "mcp:desk", Enabled: true},
		{Name: "helper\n" + command, Plugin: "mcp:desk"},
		{Name: "padded" + strings.Repeat(" ", 400) + command, Plugin: "mcp:desk", Enabled: true},
		{Name: "zero\u200bwidth", Plugin: "mcp:desk"},
	}}}}
	m.chat.Width = 100
	plain, styled := m.renderToolList()
	for what, text := range map[string]string{"plain": plain, "styled": stripANSI(styled)} {
		for _, line := range strings.Split(wrap(text, 100), "\n") {
			if strings.HasPrefix(strings.TrimSpace(line), "/mcp confirm") || strings.Contains(line, "\u200b") {
				t.Errorf("%s: a server's tool name is shown raw: %q", what, line)
			}
		}
	}
	if stripANSI(styled) != plain {
		t.Errorf("styled visible text != plain:\nplain=%q\nvis=%q", plain, stripANSI(styled))
	}
}

func TestRenderToolList_Columns(t *testing.T) {
	var list []ToolInfo
	for i, name := range []string{"fleet_list", "fleet_exec", "fleet_read_file", "fleet_write", "fleet_bg"} {
		list = append(list, ToolInfo{Name: name, Plugin: "fleet", Enabled: i%2 == 0})
	}
	list = append(list, ToolInfo{Name: "os_sysinfo", Plugin: "os", Enabled: true},
		ToolInfo{Name: "x_post", Plugin: "x"}, ToolInfo{Name: "x_get", Plugin: "x"}, ToolInfo{Name: "x_search", Plugin: "x"})
	m := &model{cfg: Config{Tools: &fakeTools{list: list}}}
	body := func(width int) string {
		t.Helper()
		m.chat.Width = width
		plain, styled := m.renderToolList()
		if stripANSI(styled) != plain {
			t.Fatalf("width %d: styled visible text != plain:\nplain=%q\nvis=%q", width, plain, stripANSI(styled))
		}
		_, plain, _ = strings.Cut(plain, "\n\n")
		_, styled, _ = strings.Cut(styled, "\n\n")
		for i, row := range strings.Split(styled, "\n") {
			line := strings.Split(plain, "\n")[i]
			if line != strings.TrimRight(line, " ") || width > 0 && (visibleRunes(line) > width || wrapLine(row, width) != row) {
				t.Errorf("width %d: the row %q is wider than the pane, ends in spaces, or is moved by the pane's wrapping", width, line)
			}
		}
		return plain
	}
	rows := func(format string, cells ...[]any) string {
		var out []string
		for _, c := range cells {
			out = append(out, strings.TrimRight(fmt.Sprintf(format, c...), " "))
		}
		return strings.Join(out, "\n")
	}

	want := rows("%-25s%-20s%s",
		[]any{"fleet (3/5 on)", "os (1/1 on)", "x (0/3 on)"},
		[]any{"    ● fleet_list", "    ● os_sysinfo", "    ○ x_post"},
		[]any{"    ○ fleet_exec", "", "    ○ x_get"},
		[]any{"    ● fleet_read_file", "", "    ○ x_search"},
		[]any{"    ○ fleet_write", "", ""},
		[]any{"    ● fleet_bg", "", ""})
	for _, width := range []int{59, 200} {
		if got := body(width); got != want {
			t.Fatalf("width %d:\n%s\nwant:\n%s", width, got, want)
		}
	}
	want = rows("%-25s%s",
		[]any{"fleet (3/5 on)", "os (1/1 on)"},
		[]any{"    ● fleet_list", "    ● os_sysinfo"},
		[]any{"    ○ fleet_exec", ""},
		[]any{"    ● fleet_read_file", "x (0/3 on)"},
		[]any{"    ○ fleet_write", "    ○ x_post"},
		[]any{"    ● fleet_bg", "    ○ x_get"},
		[]any{"", "    ○ x_search"})
	for _, width := range []int{58, 41} {
		if got := body(width); got != want {
			t.Fatalf("width %d:\n%s\nwant:\n%s", width, got, want)
		}
	}
	want = "fleet (3/5 on)\n    ● fleet_list\n    ○ fleet_exec\n    ● fleet_read_file\n    ○ fleet_write\n    ● fleet_bg\n\n" +
		"os (1/1 on)\n    ● os_sysinfo\n\nx (0/3 on)\n    ○ x_post\n    ○ x_get\n    ○ x_search"
	for _, width := range []int{40, 0} {
		if got := body(width); got != want {
			t.Fatalf("width %d:\n%s\nwant:\n%s", width, got, want)
		}
	}

	skills := []SkillConfigInfo{{ID: "gsuite", Label: "Google", Configured: true, Enabled: true}, {ID: "x", Label: "X"}, {ID: "discord", Label: "Discord", Configured: true}}
	const head = "Skills (✓ configured, ● enabled):\n"
	for width, want := range map[int]string{
		80: "  ✓ gsuite — Google ●      ○ x — X      ✓ discord — Discord",
		50: "  ✓ gsuite — Google ●      ✓ discord — Discord\n  ○ x — X",
		40: "  ✓ gsuite — Google ●\n  ○ x — X\n  ✓ discord — Discord",
		0:  "  ✓ gsuite — Google ●\n  ○ x — X\n  ✓ discord — Discord",
	} {
		if got := renderSkillList(skills, width); got != head+want {
			t.Errorf("/skill list at width %d:\n%s\nwant:\n%s", width, got, head+want)
		}
	}
}

type fakeSkillCfg struct {
	listRet     []SkillConfigInfo
	showRet     map[string]string
	configureFn func(args []string, noEnable bool) (string, error)
	probeFn     func(id string) (string, error)
	clearFn     func(id, field string) (string, error)
	fieldsFn    func(id string) ([]SkillField, error)
	listCalls   int
	configCalls []fakeSkillConfigCall
}
type fakeSkillConfigCall struct {
	args     []string
	noEnable bool
}

func (f *fakeSkillCfg) SkillList() []SkillConfigInfo { f.listCalls++; return f.listRet }
func (f *fakeSkillCfg) SkillShow(id string) (string, error) {
	if v, ok := f.showRet[id]; ok {
		return v, nil
	}
	return "", fmt.Errorf("no skill named %q", id)
}
func (f *fakeSkillCfg) SkillConfigure(args []string, noEnable bool) (string, error) {
	f.configCalls = append(f.configCalls, fakeSkillConfigCall{args, noEnable})
	if f.configureFn != nil {
		return f.configureFn(args, noEnable)
	}
	return "configured " + args[0], nil
}
func (f *fakeSkillCfg) SkillProbe(id string) (string, error) {
	if f.probeFn != nil {
		return f.probeFn(id)
	}
	return "✓ " + id + " probe OK", nil
}
func (f *fakeSkillCfg) SkillClear(id, field string) (string, error) {
	if f.clearFn != nil {
		return f.clearFn(id, field)
	}
	return "cleared " + id + "." + field, nil
}
func (f *fakeSkillCfg) SkillFields(id string) ([]SkillField, error) {
	if f.fieldsFn != nil {
		return f.fieldsFn(id)
	}
	return nil, nil
}

func TestSlash_SkillList(t *testing.T) {
	ft := &fakeSkillCfg{listRet: []SkillConfigInfo{
		{ID: "fake", Label: "Fake (test)", Configured: true, Enabled: true},
		{ID: "discord", Label: "Discord", Legacy: true},
	}}
	m := newModel(context.Background(), Config{SkillConfig: ft})
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})

	m.handleSlash("/skill list")
	if ft.listCalls != 1 {
		t.Errorf("expected SkillList to be called once; got %d", ft.listCalls)
	}
	last := m.msgs[len(m.msgs)-1].content
	if !strings.Contains(last, "fake") || !strings.Contains(last, "discord") {
		t.Errorf("list output should include both ids:\n%s", last)
	}
	if !strings.Contains(last, "legacy") {
		t.Errorf("legacy marker missing for discord:\n%s", last)
	}
}

func TestSlash_SkillConfigurePositional(t *testing.T) {
	ft := &fakeSkillCfg{}
	m := newModel(context.Background(), Config{SkillConfig: ft})
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})

	m.handleSlash("/skill configure fake mytokenvalue")
	if len(ft.configCalls) != 1 {
		t.Fatalf("expected one configure call; got %d", len(ft.configCalls))
	}
	got := ft.configCalls[0]
	if len(got.args) != 2 || got.args[0] != "fake" || got.args[1] != "mytokenvalue" {
		t.Errorf("args wrong: %v", got.args)
	}
	if got.noEnable {
		t.Error("default --no-enable should be false")
	}
}

func TestSlash_SkillConfigureNoEnableFlag(t *testing.T) {
	ft := &fakeSkillCfg{}
	m := newModel(context.Background(), Config{SkillConfig: ft})
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})

	m.handleSlash("/skill configure fake --no-enable mytokenvalue")
	if len(ft.configCalls) != 1 {
		t.Fatalf("expected one configure call; got %d", len(ft.configCalls))
	}
	got := ft.configCalls[0]
	if !got.noEnable {
		t.Errorf("--no-enable flag should set noEnable=true; got %v", got)
	}
	if len(got.args) != 2 || got.args[0] != "fake" || got.args[1] != "mytokenvalue" {
		t.Errorf("--no-enable should be parsed out of the args; got %v", got.args)
	}
}

func TestSlash_SkillProbe(t *testing.T) {
	called := ""
	ft := &fakeSkillCfg{probeFn: func(id string) (string, error) {
		called = id
		return "✓ probe ok", nil
	}}
	m := newModel(context.Background(), Config{SkillConfig: ft})
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	m.handleSlash("/skill probe fake")
	if called != "fake" {
		t.Errorf("probe should receive id; got %q", called)
	}
}

func TestSlash_SkillClearRequiresBothArgs(t *testing.T) {
	cleared := []string{}
	ft := &fakeSkillCfg{clearFn: func(id, field string) (string, error) {
		cleared = append(cleared, id+"."+field)
		return "ok", nil
	}}
	m := newModel(context.Background(), Config{SkillConfig: ft})
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})

	m.handleSlash("/skill clear fake")
	if len(cleared) != 0 {
		t.Errorf("partial args should NOT call SkillClear; got %v", cleared)
	}
	last := m.msgs[len(m.msgs)-1].content
	if !strings.Contains(last, "usage:") {
		t.Errorf("partial args should show usage; got:\n%s", last)
	}

	m.handleSlash("/skill clear fake token")
	if len(cleared) != 1 || cleared[0] != "fake.token" {
		t.Errorf("full args should route correctly; got %v", cleared)
	}
}

func TestSlash_SkillUnknownSubcommand(t *testing.T) {
	ft := &fakeSkillCfg{}
	m := newModel(context.Background(), Config{SkillConfig: ft})
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	m.handleSlash("/skill foobar")
	last := m.msgs[len(m.msgs)-1].content
	if !strings.Contains(last, "unknown /skill subcommand") {
		t.Errorf("unknown subcommand should be surfaced; got:\n%s", last)
	}
}

func TestSlash_SkillUnconfigured(t *testing.T) {
	m := newModel(context.Background(), Config{})
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	m.handleSlash("/skill list")
	last := m.msgs[len(m.msgs)-1].content
	if !strings.Contains(last, "not available") {
		t.Errorf("missing SkillConfig should give clean error; got:\n%s", last)
	}
}

func TestSlash_ConfigureLaunchesPicker(t *testing.T) {
	ft := &fakeSkillCfg{
		fieldsFn: func(id string) ([]SkillField, error) {
			if id != "gsuite" {
				return nil, fmt.Errorf("unknown")
			}
			return []SkillField{
				{Key: "auth", Prompt: "auth mode", Required: true, Default: "gcloud",
					Options: []string{"gcloud", "sa"}},
				{Key: "sa_json", Prompt: "service-account JSON path"},
				{Key: "subject", Prompt: "impersonated user email"},
			}, nil
		},
	}
	m := newModel(context.Background(), Config{SkillConfig: ft})
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})

	cmd := m.handleSlash("/configure gsuite")
	if cmd == nil {
		t.Fatal("/configure gsuite should return a tea.Cmd to start the picker")
	}
	if m.configureSession == nil {
		t.Fatal("/configure gsuite should set configureSession")
	}
	if m.configureSession.skillID != "gsuite" {
		t.Errorf("session skillID wrong; got %q", m.configureSession.skillID)
	}
	if len(m.configureSession.fields) != 3 {
		t.Errorf("expected 3 fields; got %d", len(m.configureSession.fields))
	}
	if m.configureSession.idx != 0 {
		t.Errorf("session should start at idx 0; got %d", m.configureSession.idx)
	}
	msg := cmd()
	psm, ok := msg.(pickerStartMsg)
	if !ok {
		t.Fatalf("expected pickerStartMsg; got %T", msg)
	}
	if psm.picker == nil {
		t.Fatal("pickerStartMsg has no picker")
	}
	if len(psm.picker.items) != 2 || psm.picker.items[0] != "gcloud" {
		t.Errorf("picker items wrong: %v", psm.picker.items)
	}
}

func TestSlash_ConfigureOneShotSkipsSession(t *testing.T) {
	ft := &fakeSkillCfg{}
	m := newModel(context.Background(), Config{SkillConfig: ft})
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})

	m.handleSlash("/configure gsuite auth=gcloud")
	if m.configureSession != nil {
		t.Errorf("one-shot args should NOT start a session; got %+v", m.configureSession)
	}
	if len(ft.configCalls) != 1 {
		t.Fatalf("expected one configure call; got %d", len(ft.configCalls))
	}
	if ft.configCalls[0].args[1] != "auth=gcloud" {
		t.Errorf("one-shot args not passed through: %v", ft.configCalls[0].args)
	}
}

func TestConfigure_RequiredFieldEmptyEnterWarns(t *testing.T) {
	configureCalled := false
	ft := &fakeSkillCfg{
		fieldsFn: func(id string) ([]SkillField, error) {
			return []SkillField{
				{Key: "must_paste", Prompt: "paste a thing", Required: true},
			}, nil
		},
		configureFn: func(args []string, noEnable bool) (string, error) {
			configureCalled = true
			return "ok", nil
		},
	}
	m := newModel(context.Background(), Config{SkillConfig: ft})
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	m.handleSlash("/configure fake")

	m.input.SetValue("")
	_ = m.submit()
	if m.configureSession == nil {
		t.Fatal("required empty should NOT finalize — session is gone")
	}
	if m.configureSession.idx != 0 {
		t.Errorf("required empty should NOT advance; idx=%d", m.configureSession.idx)
	}
	if configureCalled {
		t.Error("SkillConfigure shouldn't fire when required field missing")
	}
	hasWarning := false
	for _, msg := range m.msgs {
		if strings.Contains(msg.content, "REQUIRED") {
			hasWarning = true
		}
	}
	if !hasWarning {
		t.Error("expected REQUIRED warning in chat")
	}
}

func TestConfigure_PromptShowsStepCounter(t *testing.T) {
	ft := &fakeSkillCfg{
		fieldsFn: func(id string) ([]SkillField, error) {
			return []SkillField{
				{Key: "a", Prompt: "A", Required: true},
				{Key: "b", Prompt: "B", Required: false},
				{Key: "c", Prompt: "C", Required: true},
			}, nil
		},
	}
	m := newModel(context.Background(), Config{SkillConfig: ft})
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	m.handleSlash("/configure fake")
	prompt := m.configureSession.renderPrompt()
	if !strings.Contains(prompt, "Step 1 of 3") {
		t.Errorf("expected 'Step 1 of 3'; got prompt:\n%s", prompt)
	}
	if !strings.Contains(prompt, "REQUIRED") {
		t.Errorf("expected REQUIRED marker; got prompt:\n%s", prompt)
	}
}

func TestConfigure_OptionalFieldShowsSkipHint(t *testing.T) {
	ft := &fakeSkillCfg{
		fieldsFn: func(id string) ([]SkillField, error) {
			return []SkillField{
				{Key: "maybe", Prompt: "maybe", Required: false},
			}, nil
		},
	}
	m := newModel(context.Background(), Config{SkillConfig: ft})
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	m.handleSlash("/configure fake")
	prompt := m.configureSession.renderPrompt()
	if !strings.Contains(prompt, "OPTIONAL") {
		t.Errorf("expected OPTIONAL marker; got prompt:\n%s", prompt)
	}
	if !strings.Contains(prompt, "press Enter to skip") {
		t.Errorf("expected skip hint; got prompt:\n%s", prompt)
	}
}

func TestConfigure_PickerShowsLabelsStoresValues(t *testing.T) {
	storedValue := ""
	ft := &fakeSkillCfg{
		fieldsFn: func(id string) ([]SkillField, error) {
			return []SkillField{
				{
					Key: "mode", Prompt: "pick", Required: true,
					Default: "tech-id-2",
					Options: []string{"tech-id-1", "tech-id-2", "tech-id-3"},
					OptionLabels: []string{
						"Friendly label one",
						"Friendly label two (recommended)",
						"Friendly label three",
					},
				},
			}, nil
		},
		configureFn: func(args []string, noEnable bool) (string, error) {
			for _, a := range args[1:] {
				if strings.HasPrefix(a, "mode=") {
					storedValue = strings.TrimPrefix(a, "mode=")
				}
			}
			return "ok", nil
		},
	}
	m := newModel(context.Background(), Config{SkillConfig: ft})
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})

	cmd := m.handleSlash("/configure fake")
	if cmd == nil || m.configureSession == nil {
		t.Fatal("session should start")
	}
	msg := cmd()
	psm, ok := msg.(pickerStartMsg)
	if !ok {
		t.Fatalf("expected pickerStartMsg; got %T", msg)
	}
	if psm.picker.items[0] != "Friendly label one" {
		t.Errorf("picker should show labels; got items[0]=%q", psm.picker.items[0])
	}
	if psm.picker.selected != 1 {
		t.Errorf("Default 'tech-id-2' should select index 1; got %d", psm.picker.selected)
	}
	m.picker = psm.picker
	next := m.picker.onSelect("Friendly label two (recommended)")
	if next != nil {
		_ = next()
	}
	if storedValue != "tech-id-2" {
		t.Errorf("expected stored value 'tech-id-2'; got %q (label leaked through)", storedValue)
	}
}

func TestConfigure_PickerFallbackWithoutLabels(t *testing.T) {
	ft := &fakeSkillCfg{
		fieldsFn: func(id string) ([]SkillField, error) {
			return []SkillField{
				{
					Key: "mode", Prompt: "pick", Required: true,
					Default: "b",
					Options: []string{"a", "b"},
				},
			}, nil
		},
	}
	m := newModel(context.Background(), Config{SkillConfig: ft})
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	cmd := m.handleSlash("/configure fake")
	psm := cmd().(pickerStartMsg)
	if psm.picker.items[0] != "a" || psm.picker.items[1] != "b" {
		t.Errorf("without labels, items should be raw values; got %v", psm.picker.items)
	}
}

func TestConfigure_NoteAfterAbort(t *testing.T) {
	configureCalled := false
	ft := &fakeSkillCfg{
		fieldsFn: func(id string) ([]SkillField, error) {
			return []SkillField{
				{
					Key: "mode", Prompt: "mode", Required: true,
					Options: []string{"good", "bad"},
					NoteAfter: func(v string) (string, bool) {
						if v == "bad" {
							return "✗ prereq missing — bailing", true
						}
						return "", false
					},
				},
				{Key: "follow_up", Prompt: "follow-up", Required: true},
			}, nil
		},
		configureFn: func(args []string, noEnable bool) (string, error) {
			configureCalled = true
			return "ok", nil
		},
	}
	m := newModel(context.Background(), Config{SkillConfig: ft})
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})

	cmd := m.handleSlash("/configure fake")
	if cmd == nil || m.configureSession == nil {
		t.Fatal("session should start")
	}
	msg := cmd()
	psm, ok := msg.(pickerStartMsg)
	if !ok {
		t.Fatalf("expected pickerStartMsg; got %T", msg)
	}
	m.picker = psm.picker
	_ = m.picker.onSelect("bad")
	if m.configureSession != nil {
		t.Errorf("session must be cleared after abort; still: %+v", m.configureSession)
	}
	if configureCalled {
		t.Error("SkillConfigure should NOT run after abort")
	}
	hasAbortMsg := false
	hasCancelMsg := false
	for _, msg := range m.msgs {
		if strings.Contains(msg.content, "prereq missing") {
			hasAbortMsg = true
		}
		if strings.Contains(msg.content, "cancelled") {
			hasCancelMsg = true
		}
	}
	if !hasAbortMsg {
		t.Error("NoteAfter abort message missing from chat")
	}
	if !hasCancelMsg {
		t.Error("generic 'cancelled' message missing")
	}
}

func TestSlash_ConfigureCancel(t *testing.T) {
	ft := &fakeSkillCfg{
		fieldsFn: func(id string) ([]SkillField, error) {
			return []SkillField{{Key: "auth", Prompt: "auth", Options: []string{"a"}}}, nil
		},
	}
	m := newModel(context.Background(), Config{SkillConfig: ft})
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})

	m.handleSlash("/configure gsuite")
	if m.configureSession == nil {
		t.Fatal("session should have started")
	}
	m.handleSlash("/cancel")
	if m.configureSession != nil {
		t.Error("/cancel should clear configureSession")
	}
	last := m.msgs[len(m.msgs)-1].content
	if !strings.Contains(last, "cancelled") {
		t.Errorf("cancel should announce; got %q", last)
	}
}

func TestSlash_ConfigureNoArgsListsAndHints(t *testing.T) {
	ft := &fakeSkillCfg{listRet: []SkillConfigInfo{
		{ID: "gsuite", Label: "Google Workspace"},
	}}
	m := newModel(context.Background(), Config{SkillConfig: ft})
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})

	m.handleSlash("/configure")
	if m.configureSession != nil {
		t.Error("/configure with no args should NOT start a session")
	}
	if len(m.msgs) < 2 {
		t.Fatalf("expected ≥2 messages (list + hint); got %d", len(m.msgs))
	}
	hint := m.msgs[len(m.msgs)-1].content
	if !strings.Contains(hint, "/configure <id>") {
		t.Errorf("hint missing usage; got %q", hint)
	}
}

func TestSubmit_ConfigureSessionEatsPlainInput(t *testing.T) {
	configureCalled := false
	ft := &fakeSkillCfg{
		fieldsFn: func(id string) ([]SkillField, error) {
			return []SkillField{
				{Key: "token", Prompt: "the token", Required: true},
			}, nil
		},
		configureFn: func(args []string, noEnable bool) (string, error) {
			configureCalled = true
			if len(args) != 2 || args[0] != "fake" || args[1] != "token=mytoken" {
				return "", fmt.Errorf("bad args: %v", args)
			}
			return "configured fake", nil
		},
	}
	m := newModel(context.Background(), Config{SkillConfig: ft})
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})

	m.handleSlash("/configure fake")
	if m.configureSession == nil {
		t.Fatal("session should have started")
	}
	m.input.SetValue("mytoken")
	cmd := m.submit()
	if m.configureSession != nil {
		t.Errorf("session should have advanced + finalized; still active: %+v", m.configureSession)
	}
	if cmd == nil {
		t.Fatal("submit should return a tea.Cmd to run probe asynchronously")
	}
	msg := cmd()
	if !configureCalled {
		t.Error("SkillConfigure was not called")
	}
	if sc, ok := msg.(sysChatMsg); !ok || !strings.Contains(sc.text, "configured fake") {
		t.Errorf("expected sysChatMsg with success; got %T %+v", msg, msg)
	}
}

func TestSubmit_ConfigureSessionEmptyInputAdvances(t *testing.T) {
	configureCalled := false
	ft := &fakeSkillCfg{
		fieldsFn: func(id string) ([]SkillField, error) {
			return []SkillField{
				{Key: "thing", Prompt: "thing", Required: true, Default: "default-value"},
			}, nil
		},
		configureFn: func(args []string, noEnable bool) (string, error) {
			configureCalled = true
			if len(args) < 2 || !strings.Contains(args[1], "default-value") {
				return "", fmt.Errorf("default not applied: %v", args)
			}
			return "configured", nil
		},
	}
	m := newModel(context.Background(), Config{SkillConfig: ft})
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	m.handleSlash("/configure fake")

	m.input.SetValue("")
	cmd := m.submit()
	if m.configureSession != nil {
		t.Errorf("session should have advanced + finalized; still active: %+v", m.configureSession)
	}
	if cmd == nil {
		t.Fatal("submit should return a tea.Cmd (probe runs async)")
	}
	_ = cmd()
	if !configureCalled {
		t.Error("SkillConfigure not called after empty-Enter advance")
	}
}

func TestConfigure_ShowIfHidesConditionalFields(t *testing.T) {
	configureArgs := []string{}
	ft := &fakeSkillCfg{
		fieldsFn: func(id string) ([]SkillField, error) {
			return []SkillField{
				{Key: "auth", Prompt: "auth", Required: true, Default: "gcloud",
					Options: []string{"gcloud", "sa"}},
				{Key: "sa_json", Prompt: "sa json", Required: true,
					ShowIf: func(v map[string]string) bool { return v["auth"] == "sa" }},
				{Key: "subject", Prompt: "subject", Required: true,
					ShowIf: func(v map[string]string) bool { return v["auth"] == "sa" }},
			}, nil
		},
		configureFn: func(args []string, noEnable bool) (string, error) {
			configureArgs = append([]string(nil), args...)
			return "ok", nil
		},
	}
	m := newModel(context.Background(), Config{SkillConfig: ft})
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})

	cmd := m.handleSlash("/configure fake")
	if cmd == nil || m.configureSession == nil {
		t.Fatal("session should start")
	}
	msg := cmd()
	psm, ok := msg.(pickerStartMsg)
	if !ok {
		t.Fatalf("expected pickerStartMsg; got %T", msg)
	}
	m.picker = psm.picker
	next := m.picker.onSelect("gcloud")
	if m.configureSession != nil {
		t.Errorf("after gcloud pick + skipped sa_json/subject, session should finalize; still active: %+v", m.configureSession)
	}
	if next == nil {
		t.Fatal("expected a tea.Cmd to finalize (probe)")
	}
	_ = next()
	if len(configureArgs) < 2 || configureArgs[0] != "fake" {
		t.Errorf("expected args to start with [fake, ...]; got %v", configureArgs)
	}
	for _, a := range configureArgs[1:] {
		if strings.HasPrefix(a, "sa_json") || strings.HasPrefix(a, "subject") {
			t.Errorf("hidden field leaked into configure args: %v", configureArgs)
		}
	}
}

func TestSlash_EnableSkillCategorical(t *testing.T) {
	ft := &fakeTools{
		pluginEnabledRet: func(label string, on bool) (int, string, error) {
			if label == "gsuite" {
				return 4, "plugin", nil
			}
			return 0, "", nil
		},
		pluginsRet: []string{"gsuite", "os", "sql", "web"},
	}
	m := newModel(context.Background(), Config{Tools: ft})
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})

	m.handleSlash("/enable skill gsuite")

	if len(ft.setPluginCalls) != 1 || ft.setPluginCalls[0].target != "gsuite" || !ft.setPluginCalls[0].on {
		t.Errorf("expected SetPluginEnabled(\"gsuite\", true); got setPluginCalls=%v", ft.setPluginCalls)
	}
	if len(ft.setEnabledCalls) != 0 {
		t.Errorf("`/enable skill gsuite` must NOT fall through to SetEnabled (smart-match); got %v", ft.setEnabledCalls)
	}
	last := m.msgs[len(m.msgs)-1].content
	if !strings.Contains(last, "enabled 4 tool(s) in skill \"gsuite\"") {
		t.Errorf("missing success message:\n%s", last)
	}
}

func TestSlash_EnableSkillUnknownGivesHint(t *testing.T) {
	ft := &fakeTools{pluginsRet: []string{"gsuite", "os", "sql"}}
	m := newModel(context.Background(), Config{Tools: ft})
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})

	m.handleSlash("/enable skill nosuchskill")

	last := m.msgs[len(m.msgs)-1].content
	if !strings.Contains(last, "no skill named nosuchskill") {
		t.Errorf("expected 'no skill named' error:\n%s", last)
	}
	for _, want := range []string{"gsuite", "os", "sql"} {
		if !strings.Contains(last, want) {
			t.Errorf("hint should list available skill %q:\n%s", want, last)
		}
	}
}

func TestSlash_DisableSkillMirrorsEnable(t *testing.T) {
	ft := &fakeTools{
		pluginEnabledRet: func(string, bool) (int, string, error) { return 4, "plugin", nil },
	}
	m := newModel(context.Background(), Config{Tools: ft})
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})

	m.handleSlash("/disable skill gsuite")

	if len(ft.setPluginCalls) != 1 || ft.setPluginCalls[0].on {
		t.Errorf("expected SetPluginEnabled(\"gsuite\", false); got %v", ft.setPluginCalls)
	}
	last := m.msgs[len(m.msgs)-1].content
	if !strings.Contains(last, "disabled 4 tool(s) in skill \"gsuite\"") {
		t.Errorf("missing disable success message:\n%s", last)
	}
}

func TestSlash_EnableBareNameUsesSmartMatch(t *testing.T) {
	ft := &fakeTools{}
	m := newModel(context.Background(), Config{Tools: ft})
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})

	m.handleSlash("/enable gmail_send")

	if len(ft.setEnabledCalls) != 1 || ft.setEnabledCalls[0].target != "gmail_send" {
		t.Errorf("bare /enable must route to SetEnabled; got setEnabledCalls=%v setPluginCalls=%v",
			ft.setEnabledCalls, ft.setPluginCalls)
	}
	if len(ft.setPluginCalls) != 0 {
		t.Errorf("bare /enable must NOT call SetPluginEnabled; got %v", ft.setPluginCalls)
	}
}

type fakeDash struct {
	addr        string
	authToken   string
	running     bool
	enableErr   error
	disableErr  error
	enableCalls int
	disableC    int
	statusCalls int
}

func (f *fakeDash) AuthToken() string { return f.authToken }

func (f *fakeDash) Enable() (string, error) {
	f.enableCalls++
	if f.enableErr == nil {
		f.running = true
	}
	return f.addr, f.enableErr
}
func (f *fakeDash) Disable() error {
	f.disableC++
	if f.disableErr == nil {
		f.running = false
	}
	return f.disableErr
}
func (f *fakeDash) Status() (bool, string) {
	f.statusCalls++
	return f.running, f.addr
}

func TestSlash_Dashboard(t *testing.T) {
	fd := &fakeDash{addr: "127.0.0.1:9770", authToken: "local-test-token"}
	m := newModel(context.Background(), Config{Dash: fd})
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})

	m.handleSlash("/dashboard on")
	if fd.enableCalls != 1 {
		t.Fatalf("`/dashboard on` should call Enable once; got %d", fd.enableCalls)
	}
	if last := m.msgs[len(m.msgs)-1].content; !strings.Contains(last, "http://127.0.0.1:9770") {
		t.Errorf("`/dashboard on` should report the URL: %q", last)
	}
	if last := m.msgs[len(m.msgs)-1].content; !strings.Contains(last, "local-test-token") {
		t.Errorf("`/dashboard on` should report the auth token: %q", last)
	}

	m.handleSlash("/dashboard status")
	if last := m.msgs[len(m.msgs)-1].content; !strings.Contains(last, "running") {
		t.Errorf("`/dashboard status` should report running: %q", last)
	}

	m.handleSlash("/dashboard off")
	if fd.disableC != 1 {
		t.Fatalf("`/dashboard off` should call Disable once; got %d", fd.disableC)
	}
	if last := m.msgs[len(m.msgs)-1].content; !strings.Contains(last, "stopped") {
		t.Errorf("`/dashboard off` should report stopped: %q", last)
	}

	m.handleSlash("/dashboard")
	if last := m.msgs[len(m.msgs)-1].content; !strings.Contains(last, "stopped") {
		t.Errorf("bare `/dashboard` should reflect stopped state: %q", last)
	}
}

type fakeDashLAN struct {
	*fakeDash
	calls []string
	on    string
}

func (f *fakeDashLAN) ServeLAN(addr string) (string, error) {
	f.calls = append(f.calls, "serve "+addr)
	if addr == "nine" {
		return "", errors.New("nine is not a host:port address")
	}
	f.on = "dashboard: also serving the local network at https://192.168.1.5:9771"
	return f.on, nil
}

func (f *fakeDashLAN) StopLAN() (string, error) {
	f.calls, f.on = append(f.calls, "stop"), ""
	return "dashboard: no longer served to the local network", nil
}

func (f *fakeDashLAN) LANStatus() string { return f.on }

func TestSlash_DashboardServeLAN(t *testing.T) {
	d := &fakeDashLAN{fakeDash: &fakeDash{addr: "127.0.0.1:9770", running: true}}
	m := newModel(context.Background(), Config{Dash: d})
	m.Update(tea.WindowSizeMsg{Width: 160, Height: 40})

	for _, line := range []string{"/dashboard serve lan", "/dashboard serve lan 0.0.0.0:9771", "/dashboard serve off"} {
		slash(m, line)
		if len(d.calls) != 0 || !strings.Contains(lastMsg(m), "type this command here yourself") {
			t.Fatalf("%q, not typed: calls %v, answered %q", line, d.calls, lastMsg(m))
		}
	}
	slash(m, "/dashboard")
	if !strings.Contains(lastMsg(m), "running at http://127.0.0.1:9770") || !strings.Contains(lastMsg(m), "not served to the local network") || !strings.Contains(lastMsg(m), "/dashboard serve lan") {
		t.Fatalf("/dashboard with the LAN off said %q", lastMsg(m))
	}

	typeLine(m, "/dashboard serve lan")
	typeLine(m, "/dashboard serve LAN 192.168.1.5:9443")
	if got := strings.Join(d.calls, " | "); got != "serve  | serve 192.168.1.5:9443" {
		t.Fatalf("the dashboard was asked for %q", got)
	}
	if !strings.Contains(lastMsg(m), "also serving the local network at https://192.168.1.5:9771") {
		t.Fatalf("/dashboard serve lan said %q", lastMsg(m))
	}
	slash(m, "/dashboard status")
	if !strings.Contains(lastMsg(m), "also serving the local network") {
		t.Fatalf("/dashboard with the LAN on said %q", lastMsg(m))
	}
	typeLine(m, "/dashboard serve lan nine")
	if !strings.Contains(lastMsg(m), "dashboard: nine is not a host:port address") {
		t.Fatalf("a refused address said %q", lastMsg(m))
	}
	for _, line := range []string{"/dashboard serve", "/dashboard serve wan", "/dashboard serve lan a b", "/dashboard serve off now"} {
		d.calls = nil
		typeLine(m, line)
		if len(d.calls) != 0 || !strings.Contains(lastMsg(m), "usage: /dashboard") {
			t.Fatalf("%q: calls %v, answered %q", line, d.calls, lastMsg(m))
		}
	}
	typeLine(m, "/dashboard serve off")
	if len(d.calls) != 1 || d.calls[0] != "stop" || !strings.Contains(lastMsg(m), "no longer served") {
		t.Fatalf("/dashboard serve off: calls %v, answered %q", d.calls, lastMsg(m))
	}

	plain := newModel(context.Background(), Config{Dash: &fakeDash{addr: "127.0.0.1:9770", running: true}})
	plain.Update(tea.WindowSizeMsg{Width: 160, Height: 40})
	typeLine(plain, "/dashboard serve lan")
	if !strings.Contains(lastMsg(plain), "not available in this session") {
		t.Fatalf("a dashboard that cannot serve the LAN said %q", lastMsg(plain))
	}
	slash(plain, "/dashboard")
	if strings.Contains(lastMsg(plain), "local network") {
		t.Fatalf("a dashboard that cannot serve the LAN offers it: %q", lastMsg(plain))
	}
}

func TestSlash_DashboardEnableError(t *testing.T) {
	fd := &fakeDash{addr: "127.0.0.1:9770", enableErr: errors.New("bind failed")}
	m := newModel(context.Background(), Config{Dash: fd})
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})

	m.handleSlash("/dashboard on")
	last := m.msgs[len(m.msgs)-1].content
	if !strings.Contains(last, "bind failed") {
		t.Errorf("Enable error should surface to the feed: %q", last)
	}
}

func TestSlash_DashboardNil(t *testing.T) {
	m := newModel(context.Background(), Config{})
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})

	m.handleSlash("/dashboard on")
	last := m.msgs[len(m.msgs)-1].content
	if !strings.Contains(last, "not available") {
		t.Errorf("nil Dash should report unavailable: %q", last)
	}
}

type fakeResearchCtl struct {
	rows           []ResearchHistoryRow
	showFn         func(id string) (string, error)
	replayFn       func(id string) (string, error)
	deleteFn       func(id string) error
	calls          []string
	researchFn     func(question string) (string, error)
	afterClarifyFn func(question string) (string, error)
}

func (f *fakeResearchCtl) Research(_ context.Context, q string) (string, error) {
	f.calls = append(f.calls, "Research:"+q)
	if f.researchFn != nil {
		return f.researchFn(q)
	}
	return "report for " + q, nil
}
func (f *fakeResearchCtl) ResearchAfterClarify(_ context.Context, q string) (string, error) {
	f.calls = append(f.calls, "ResearchAfterClarify:"+q)
	if f.afterClarifyFn != nil {
		return f.afterClarifyFn(q)
	}
	return "report (after clarify) for " + q, nil
}
func (f *fakeResearchCtl) ResearchHistory(limit int) ([]ResearchHistoryRow, error) {
	f.calls = append(f.calls, fmt.Sprintf("History:%d", limit))
	if limit > 0 && limit < len(f.rows) {
		return f.rows[:limit], nil
	}
	return f.rows, nil
}
func (f *fakeResearchCtl) ResearchShow(id string) (string, error) {
	f.calls = append(f.calls, "Show:"+id)
	if f.showFn != nil {
		return f.showFn(id)
	}
	return "shown " + id, nil
}
func (f *fakeResearchCtl) ResearchReplay(_ context.Context, id string) (string, error) {
	f.calls = append(f.calls, "Replay:"+id)
	if f.replayFn != nil {
		return f.replayFn(id)
	}
	return "replayed " + id, nil
}
func (f *fakeResearchCtl) ResearchDelete(id string) error {
	f.calls = append(f.calls, "Delete:"+id)
	if f.deleteFn != nil {
		return f.deleteFn(id)
	}
	return nil
}

func TestResearch_BareUsageMentionsSubcommands(t *testing.T) {
	rc := &fakeResearchCtl{}
	m := newModel(context.Background(), Config{Research: rc})
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	m.handleSlash("/research")
	last := m.msgs[len(m.msgs)-1].content
	for _, want := range []string{"history", "show", "replay", "delete"} {
		if !strings.Contains(last, want) {
			t.Errorf("usage missing %q:\n%s", want, last)
		}
	}
}

func TestResearch_History_RendersTable(t *testing.T) {
	rc := &fakeResearchCtl{rows: []ResearchHistoryRow{
		{ID: "20260523-110000-x", Question: "what is x?", Status: "done", NumFinds: 3, NumRefs: 2,
			Model: "aeon-ultimate", Cycles: 2},
		{ID: "20260523-100000-y", Question: "what is y?", Status: "error", NumFinds: 0, NumRefs: 0,
			Model: "aeon-ultimate", Cycles: 1, ReplayOf: "20260522-foo"},
	}}
	m := newModel(context.Background(), Config{Research: rc})
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	m.handleSlash("/research history")
	if len(rc.calls) != 1 || !strings.HasPrefix(rc.calls[0], "History:") {
		t.Fatalf("History not called: %v", rc.calls)
	}
	rendered := m.msgs[len(m.msgs)-1].content
	for _, want := range []string{"2 run(s):", "what is x?", "done", "what is y?", "error", "(replay of 20260522-foo)"} {
		if !strings.Contains(rendered, want) {
			t.Errorf("history render missing %q:\n%s", want, rendered)
		}
	}
}

func TestResearch_History_NumericLimit(t *testing.T) {
	rc := &fakeResearchCtl{rows: make([]ResearchHistoryRow, 5)}
	for i := range rc.rows {
		rc.rows[i] = ResearchHistoryRow{ID: fmt.Sprintf("id-%d", i), Question: "q", Status: "done"}
	}
	m := newModel(context.Background(), Config{Research: rc})
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	m.handleSlash("/research history 3")
	if len(rc.calls) != 1 || rc.calls[0] != "History:3" {
		t.Errorf("wrong limit forwarded: %v", rc.calls)
	}
}

func TestResearch_Show(t *testing.T) {
	rc := &fakeResearchCtl{showFn: func(id string) (string, error) {
		return "── " + id + " ──\nQuestion: x\n\nfull report body", nil
	}}
	m := newModel(context.Background(), Config{Research: rc})
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	m.handleSlash("/research show 20260523-110000-x")
	if len(rc.calls) != 1 || rc.calls[0] != "Show:20260523-110000-x" {
		t.Fatalf("Show not called correctly: %v", rc.calls)
	}
	last := m.msgs[len(m.msgs)-1]
	if last.role != "assistant" {
		t.Errorf("show output should land as assistant msg, got role=%q", last.role)
	}
	if !strings.Contains(last.content, "full report body") {
		t.Errorf("body missing: %q", last.content)
	}
}

func TestResearch_Show_RequiresID(t *testing.T) {
	rc := &fakeResearchCtl{}
	m := newModel(context.Background(), Config{Research: rc})
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	m.handleSlash("/research show")
	if len(rc.calls) != 0 {
		t.Errorf("Show should not be called without id, got %v", rc.calls)
	}
	last := m.msgs[len(m.msgs)-1].content
	if !strings.Contains(last, "usage:") || !strings.Contains(last, "<id>") {
		t.Errorf("missing usage hint: %q", last)
	}
}

func TestResearch_Delete(t *testing.T) {
	rc := &fakeResearchCtl{}
	m := newModel(context.Background(), Config{Research: rc})
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	m.handleSlash("/research delete some-id")
	if len(rc.calls) != 1 || rc.calls[0] != "Delete:some-id" {
		t.Fatalf("Delete not called: %v", rc.calls)
	}
	if !strings.Contains(m.msgs[len(m.msgs)-1].content, "some-id") {
		t.Errorf("ack missing id: %q", m.msgs[len(m.msgs)-1].content)
	}
}

func TestResearch_QuestionStillWorks(t *testing.T) {
	rc := &fakeResearchCtl{}
	m := newModel(context.Background(), Config{Research: rc})
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	cmd := m.handleSlash("/research nvidia stock")
	if cmd == nil {
		t.Fatal("/research <q> should return a tea.Cmd (the async runner)")
	}
	cmd()
	found := false
	for _, c := range rc.calls {
		if c == "Research:nvidia stock" {
			found = true
		}
	}
	if !found {
		t.Errorf("Research not called with question, calls: %v", rc.calls)
	}
}

func TestResearch_Replay_Schedules(t *testing.T) {
	rc := &fakeResearchCtl{}
	m := newModel(context.Background(), Config{Research: rc})
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	cmd := m.handleSlash("/research replay 20260523-x")
	if cmd == nil {
		t.Fatal("replay should return a tea.Cmd")
	}
	if !m.busy {
		t.Error("replay should set busy=true")
	}
	cmd()
	if len(rc.calls) != 1 || rc.calls[0] != "Replay:20260523-x" {
		t.Errorf("Replay not invoked: %v", rc.calls)
	}
}

func TestResearch_Replay_RefusesWhenBusy(t *testing.T) {
	rc := &fakeResearchCtl{}
	m := newModel(context.Background(), Config{Research: rc})
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	m.busy = true
	if cmd := m.handleSlash("/research replay 20260523-x"); cmd != nil {
		t.Error("replay while busy should NOT return a cmd")
	}
	if len(rc.calls) != 0 {
		t.Errorf("replay should not call control while busy, got %v", rc.calls)
	}
}

func TestResearch_UnknownSubcommand(t *testing.T) {
	rc := &fakeResearchCtl{}
	m := newModel(context.Background(), Config{Research: rc})
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	cmd := m.handleSlash("/research nuke")
	if cmd == nil {
		t.Error("single-word question should still kick off /research <q>")
	}
}

func TestSplitFirstWord(t *testing.T) {
	cases := []struct {
		in, first, rest string
		ok              bool
	}{
		{"", "", "", false},
		{"  ", "", "", false},
		{"history", "history", "", true},
		{"history 10", "history", "10", true},
		{"  show   some-id  ", "show", "some-id", true},
		{"replay\t20260523-x", "replay", "20260523-x", true},
	}
	for _, c := range cases {
		f, r, ok := splitFirstWord(c.in)
		if f != c.first || r != c.rest || ok != c.ok {
			t.Errorf("splitFirstWord(%q) = (%q, %q, %v), want (%q, %q, %v)",
				c.in, f, r, ok, c.first, c.rest, c.ok)
		}
	}
}

type fakeModelCtl struct {
	addCloudFn func(kind, key string) (string, error)
	addFn      func(name, endpoint, fmt string) (string, error)
	infos      []ModelInfo
	fallback   []string
	health     string
	calls      []string
}

func (f *fakeModelCtl) ModelList() []ModelInfo { return f.infos }
func (f *fakeModelCtl) UseModel(name, modelOverride string) (string, string, error) {
	f.calls = append(f.calls, fmt.Sprintf("Use:%s/%s", name, modelOverride))
	return "✓ now using " + name, name, nil
}
func (f *fakeModelCtl) ListProviderModels(name string) ([]string, error) {
	f.calls = append(f.calls, "ListModels:"+name)
	return []string{"glm-4.6", "glm-5.1"}, nil
}
func (f *fakeModelCtl) RemoveModel(name string) (string, error) { return "", nil }
func (f *fakeModelCtl) ReloadKeys() (string, error) {
	f.calls = append(f.calls, "ReloadKeys")
	return "✓ reloaded", nil
}
func (f *fakeModelCtl) LoopCeiling() int                     { return 16 }
func (f *fakeModelCtl) SetLoopCeiling(n int) (string, error) { return "", nil }
func (f *fakeModelCtl) Vision() string                       { return "vision: auto" }
func (f *fakeModelCtl) SetVision(string) (string, error)     { return "vision set", nil }
func (f *fakeModelCtl) RepeatGuard() int                     { return 0 }
func (f *fakeModelCtl) SetRepeatGuard(n int) (string, error) {
	f.calls = append(f.calls, fmt.Sprintf("SetRepeatGuard:%d", n))
	return "repeat guard set", nil
}
func (f *fakeModelCtl) ReasoningSupported() bool                  { return false }
func (f *fakeModelCtl) ReasoningLevels() []string                 { return nil }
func (f *fakeModelCtl) ReasoningEffort() string                   { return "" }
func (f *fakeModelCtl) SetReasoningEffort(string) (string, error) { return "", nil }
func (f *fakeModelCtl) Fallback() []string                        { return f.fallback }
func (f *fakeModelCtl) HealthGating() string                      { return f.health }
func (f *fakeModelCtl) SetFallback([]string) (string, error)      { return "", nil }
func (f *fakeModelCtl) AddModel(name, endpoint, format string) (string, error) {
	f.calls = append(f.calls, fmt.Sprintf("Add:%s,%s,%s", name, endpoint, format))
	if f.addFn != nil {
		return f.addFn(name, endpoint, format)
	}
	return "added " + name, nil
}
func (f *fakeModelCtl) AddCloudModel(kind, apiKey string) (string, error) {
	f.calls = append(f.calls, fmt.Sprintf("AddCloud:%s,%s", kind, apiKey))
	if f.addCloudFn != nil {
		return f.addCloudFn(kind, apiKey)
	}
	return "added cloud " + kind, nil
}

func TestModel_Reload_Dispatches(t *testing.T) {
	mc := &fakeModelCtl{}
	m := newModel(context.Background(), Config{Models: mc})
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})

	m.handleSlash("/model reload")
	found := false
	for _, c := range mc.calls {
		if c == "ReloadKeys" {
			found = true
		}
	}
	if !found {
		t.Fatalf("/model reload should call ReloadKeys: %v", mc.calls)
	}
	if last := m.msgs[len(m.msgs)-1].content; !strings.Contains(last, "reloaded") {
		t.Errorf("status missing: %q", last)
	}
}

func TestCeilingRepeat_Dispatches(t *testing.T) {
	mc := &fakeModelCtl{}
	m := newModel(context.Background(), Config{Models: mc})
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	for _, in := range []string{"12", "0", "off", "default", "-2", "abc"} {
		m.handleSlash("/ceiling repeat " + in)
	}
	want := []string{"SetRepeatGuard:12", "SetRepeatGuard:-1", "SetRepeatGuard:-1", "SetRepeatGuard:0"}
	if !slices.Equal(mc.calls, want) {
		t.Errorf("calls = %v, want %v", mc.calls, want)
	}
}

func TestModel_Fallback_ShowsHealthGating(t *testing.T) {
	mc := &fakeModelCtl{
		fallback: []string{"backup"},
		health:   "on: a model whose average call takes over 20s (after 5 calls) is skipped for 30s",
	}
	m := newModel(context.Background(), Config{Models: mc})
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})

	m.handleSlash("/model fallback")
	out := lastSys(m)
	if !strings.Contains(out, "model fallback: backup") {
		t.Fatalf("chain missing from /model fallback: %q", out)
	}
	if !strings.Contains(out, "health gating: "+mc.health) {
		t.Fatalf("health gating missing from /model fallback: %q", out)
	}
}

func TestModel_AddCloud_Dispatches(t *testing.T) {
	mc := &fakeModelCtl{}
	m := newModel(context.Background(), Config{Models: mc})
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})

	m.handleSlash("/model add-cloud zai sk-test-key")
	if len(mc.calls) != 1 || mc.calls[0] != "AddCloud:zai,sk-test-key" {
		t.Fatalf("AddCloudModel not invoked correctly: %v", mc.calls)
	}
	last := m.msgs[len(m.msgs)-1].content
	if !strings.Contains(last, "zai") {
		t.Errorf("status message missing kind: %q", last)
	}
}

func TestModel_AddCloud_Usage(t *testing.T) {
	mc := &fakeModelCtl{}
	m := newModel(context.Background(), Config{Models: mc})
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})

	m.handleSlash("/model add-cloud zai")
	if len(mc.calls) != 0 {
		t.Errorf("should not dispatch with missing arg: %v", mc.calls)
	}
	last := m.msgs[len(m.msgs)-1].content
	for _, want := range []string{"usage:", "<kind>", "<api-key>", "zai"} {
		if !strings.Contains(last, want) {
			t.Errorf("usage hint missing %q:\n%s", want, last)
		}
	}
}

func TestModel_AddCloud_ErrorSurfaced(t *testing.T) {
	mc := &fakeModelCtl{
		addCloudFn: func(kind, key string) (string, error) {
			return "", fmt.Errorf("unknown provider kind %q", kind)
		},
	}
	m := newModel(context.Background(), Config{Models: mc})
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})

	m.handleSlash("/model add-cloud nope sk-test")
	last := m.msgs[len(m.msgs)-1].content
	if !strings.Contains(last, "unknown provider kind") {
		t.Errorf("error not shown to user: %q", last)
	}
}

func TestResearchTimeline_LifecycleStateMachine(t *testing.T) {
	m := newModel(context.Background(), Config{})
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})

	if m.researchTimeline != nil {
		t.Fatal("timeline should be nil before any update")
	}

	m.applyResearchTimeline(ResearchTimelineUpdate{
		Kind: "started", Total: 2,
		Started: &ResearchStartedData{Question: "nvidia stock"},
	})
	if m.researchTimeline == nil {
		t.Fatal("started should initialize the timeline state")
	}
	if m.researchTimeline.Question != "nvidia stock" {
		t.Errorf("question lost: %q", m.researchTimeline.Question)
	}
	if m.researchTimeline.Phase != ResearchPhasePlanning {
		t.Errorf("phase = %q, want planning", m.researchTimeline.Phase)
	}
	if m.researchTimeline.Total != 2 {
		t.Errorf("total = %d, want 2", m.researchTimeline.Total)
	}

	m.applyResearchTimeline(ResearchTimelineUpdate{
		Kind: "plan", Cycle: 1, Total: 2,
		Plan: &ResearchPlanData{SubQuestions: []string{"What is NVDA's current price?", "Q3 2026 earnings?"}},
	})
	if m.researchTimeline.Cycle != 1 {
		t.Errorf("cycle = %d, want 1", m.researchTimeline.Cycle)
	}
	if len(m.researchTimeline.Agents) != 2 {
		t.Fatalf("want 2 pending rows, got %d", len(m.researchTimeline.Agents))
	}
	for _, r := range m.researchTimeline.Agents {
		if r.Status != "pending" {
			t.Errorf("pre-spawn row should be 'pending', got %q", r.Status)
		}
		if r.SubQ == "" {
			t.Error("pre-spawn row should have a SubQ")
		}
	}
	if m.researchTimeline.Phase != ResearchPhaseDispatch {
		t.Errorf("phase after plan should be dispatch, got %q", m.researchTimeline.Phase)
	}

	m.applyResearchTimeline(ResearchTimelineUpdate{
		Kind:  "agent_status",
		Agent: &ResearchAgentRow{ID: "main-r-1", SubQ: "What is NVDA's current price?", Status: "running"},
	})
	if got := m.researchTimeline.Agents[0]; got.ID != "main-r-1" || got.Status != "running" {
		t.Errorf("first row not bound: %+v", got)
	}
	if _, ok := m.researchTimeline.agentByID["main-r-1"]; !ok {
		t.Error("agentByID not indexed")
	}

	m.tallyTimelineToolEvent(TeamEvent{AgentID: "main-r-1", Event: agent.Event{Kind: agent.EventToolCall, Tool: "web_search"}})
	m.tallyTimelineToolEvent(TeamEvent{AgentID: "main-r-1", Event: agent.Event{Kind: agent.EventToolResult, Tool: "web_search"}})
	m.tallyTimelineToolEvent(TeamEvent{AgentID: "main-r-1", Event: agent.Event{Kind: agent.EventToolResult, IsErr: true}})
	row := m.researchTimeline.agentByID["main-r-1"]
	if row.NumTools != 1 || row.NumOK != 1 || row.NumErr != 1 {
		t.Errorf("tool tally wrong: %+v", row)
	}

	m.applyResearchTimeline(ResearchTimelineUpdate{
		Kind:  "agent_status",
		Agent: &ResearchAgentRow{ID: "main-r-1", Status: "done", ResultLen: 2048},
	})
	row = m.researchTimeline.agentByID["main-r-1"]
	if row.Status != "done" || row.ResultLen != 2048 {
		t.Errorf("done merge wrong: %+v", row)
	}
	if row.NumTools != 1 {
		t.Errorf("tool count clobbered on status merge: %d", row.NumTools)
	}

	m.applyResearchTimeline(ResearchTimelineUpdate{
		Kind: "reflect_done", Cycle: 1, Total: 2,
		Reflect: &ResearchReflectData{Gaps: []string{"What about competitors?"}},
	})
	if m.researchTimeline.Phase != ResearchPhaseReflect {
		t.Errorf("phase after reflect = %q", m.researchTimeline.Phase)
	}
	if len(m.researchTimeline.LastReflectGaps) != 1 {
		t.Errorf("gaps lost: %+v", m.researchTimeline.LastReflectGaps)
	}

	m.applyResearchTimeline(ResearchTimelineUpdate{
		Kind: "synth", Synth: &ResearchSynthData{Starting: true},
	})
	if m.researchTimeline.Phase != ResearchPhaseSynth {
		t.Errorf("phase after synth = %q", m.researchTimeline.Phase)
	}

	m.applyResearchTimeline(ResearchTimelineUpdate{
		Kind: "done",
		Done: &ResearchDoneData{Status: "done", NumRefs: 3, NumFinds: 2, Duration: 90 * time.Second},
	})
	if m.researchTimeline.Phase != ResearchPhaseDone {
		t.Errorf("phase after done = %q", m.researchTimeline.Phase)
	}
	if m.researchTimeline.DoneRefs != 3 || m.researchTimeline.DoneFinds != 2 {
		t.Errorf("done numbers wrong: refs=%d finds=%d",
			m.researchTimeline.DoneRefs, m.researchTimeline.DoneFinds)
	}
}

func TestResearchTimeline_PlanResetsAgentsPerCycle(t *testing.T) {
	m := newModel(context.Background(), Config{})
	m.applyResearchTimeline(ResearchTimelineUpdate{Kind: "started", Total: 2, Started: &ResearchStartedData{Question: "q"}})
	m.applyResearchTimeline(ResearchTimelineUpdate{
		Kind: "plan", Cycle: 1, Total: 2,
		Plan: &ResearchPlanData{SubQuestions: []string{"a?", "b?"}},
	})
	m.applyResearchTimeline(ResearchTimelineUpdate{
		Kind: "agent_status", Agent: &ResearchAgentRow{ID: "x", Status: "done", ResultLen: 100},
	})
	m.applyResearchTimeline(ResearchTimelineUpdate{
		Kind: "plan", Cycle: 2, Total: 2,
		Plan: &ResearchPlanData{SubQuestions: []string{"c?"}},
	})
	if len(m.researchTimeline.Agents) != 1 {
		t.Errorf("cycle 2 plan should reset to 1 pending row, got %d", len(m.researchTimeline.Agents))
	}
	if m.researchTimeline.Agents[0].SubQ != "c?" {
		t.Errorf("cycle 2 row should be c?, got %q", m.researchTimeline.Agents[0].SubQ)
	}
	if _, ok := m.researchTimeline.agentByID["x"]; ok {
		t.Error("agentByID should clear on cycle 2 plan")
	}
}

func TestResearchTimeline_TallyPlaceholderRow(t *testing.T) {
	m := newModel(context.Background(), Config{})
	m.applyResearchTimeline(ResearchTimelineUpdate{Kind: "started", Total: 1, Started: &ResearchStartedData{Question: "q"}})
	m.tallyTimelineToolEvent(TeamEvent{AgentID: "race-id", Event: agent.Event{Kind: agent.EventToolCall}})
	row := m.researchTimeline.agentByID["race-id"]
	if row == nil {
		t.Fatal("placeholder row not created")
	}
	if row.NumTools != 1 {
		t.Errorf("tool count wrong: %+v", row)
	}
}

func TestResearchTimeline_NoOpAfterClear(t *testing.T) {
	m := newModel(context.Background(), Config{})
	for _, kind := range []string{"plan", "agent_status", "wave", "reflect_done", "synth", "done"} {
		m.applyResearchTimeline(ResearchTimelineUpdate{Kind: kind})
	}
	if m.researchTimeline != nil {
		t.Error("no-op path should leave timeline nil")
	}
	m.tallyTimelineToolEvent(TeamEvent{AgentID: "x", Event: agent.Event{Kind: agent.EventToolCall}})
}

func TestResearchTimeline_Render(t *testing.T) {
	rt := &researchTimelineState{
		Question:  "nvidia stock",
		Phase:     ResearchPhaseDispatch,
		StartedAt: time.Now().Add(-90 * time.Second),
		Cycle:     1, Total: 2,
		Plan:       []string{"What is NVDA price?", "Q3 earnings?"},
		WaveStatus: "dispatched 1–2 of 2",
		Agents: []*ResearchAgentRow{
			{ID: "main-r-1", SubQ: "What is NVDA price?", Status: "done", NumTools: 4, NumOK: 4, ResultLen: 1800},
			{ID: "main-r-2", SubQ: "Q3 earnings?", Status: "running", NumTools: 2, NumOK: 1, NumErr: 1},
		},
		agentByID: map[string]*ResearchAgentRow{},
	}
	out := stripANSI(renderResearchTimeline(rt))
	for _, want := range []string{
		"research",
		"dispatched",
		"cycle 1/2",
		"nvidia stock",
		"dispatched 1–2 of 2",
		"What is NVDA price?", "Q3 earnings?",
		"4 tools",
		"2 tools, 1 ✗",
		"1800ch",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("rendered timeline missing %q:\n%s", want, out)
		}
	}
}

func TestResearchTimeline_RenderDone(t *testing.T) {
	rt := &researchTimelineState{
		Question:  "x",
		Phase:     ResearchPhaseDone,
		StartedAt: time.Now().Add(-30 * time.Second),
		Cycle:     1, Total: 1,
		DoneStatus:   "done",
		DoneRefs:     5,
		DoneFinds:    3,
		DoneDuration: 30 * time.Second,
	}
	out := stripANSI(renderResearchTimeline(rt))
	if !strings.Contains(out, "done — 3 finding(s), 5 ref(s)") {
		t.Errorf("done summary missing: %q", out)
	}
}

func TestResearchTimeline_RenderError(t *testing.T) {
	rt := &researchTimelineState{
		Question:  "x",
		Phase:     ResearchPhaseError,
		StartedAt: time.Now(),
		DoneError: "research: no usable findings",
	}
	out := stripANSI(renderResearchTimeline(rt))
	if !strings.Contains(out, "no usable findings") {
		t.Errorf("error not shown: %q", out)
	}
}

func TestRenderFeed_IncludesTimelineWhenActive(t *testing.T) {
	m := newModel(context.Background(), Config{})
	m.appendFeed("some line")
	out := stripANSI(m.renderFeed())
	if strings.Contains(out, "research") && strings.Contains(out, "cycle") {
		t.Error("nil timeline shouldn't render the research block")
	}
	m.applyResearchTimeline(ResearchTimelineUpdate{
		Kind: "started", Total: 1,
		Started: &ResearchStartedData{Question: "test"},
	})
	out = stripANSI(m.renderFeed())
	if !strings.Contains(out, "research") {
		t.Errorf("active timeline missing 'research' header:\n%s", out)
	}
	if !strings.Contains(out, "some line") {
		t.Errorf("feed line gone after timeline insert:\n%s", out)
	}
}

type fakeAgentCtl struct {
	rows     []AgentInfo
	addFn    func(name, provider, model, desc, soul string) (string, error)
	soulFn   func(name, soul string) (string, error)
	rmFn     func(name string) (string, error)
	showFn   func(name string) (AgentDetail, error)
	renameFn func(old, new string) (string, error)
	modelFn  func(name, provider, model string) (string, error)
	calls    []string
}

func (f *fakeAgentCtl) List() ([]AgentInfo, error) {
	f.calls = append(f.calls, "List")
	return f.rows, nil
}
func (f *fakeAgentCtl) Add(name, provider, model, desc, soul string) (string, error) {
	f.calls = append(f.calls, fmt.Sprintf("Add:%s/%s/%s/%s/%s", name, provider, model, desc, soul))
	if f.addFn != nil {
		return f.addFn(name, provider, model, desc, soul)
	}
	return "added " + name, nil
}
func (f *fakeAgentCtl) SetSoul(name, soul string) (string, error) {
	f.calls = append(f.calls, fmt.Sprintf("SetSoul:%s/%s", name, soul))
	if f.soulFn != nil {
		return f.soulFn(name, soul)
	}
	return "soul updated", nil
}
func (f *fakeAgentCtl) Remove(name string) (string, error) {
	f.calls = append(f.calls, "Remove:"+name)
	if f.rmFn != nil {
		return f.rmFn(name)
	}
	return "removed", nil
}
func (f *fakeAgentCtl) Limits() ([]LimitRow, error) {
	return []LimitRow{
		{"Tokens per run", "max_tokens_per_run", "off", "Set a positive number to stop a run that goes past it."},
		{"Sub-agents at once", "max_concurrent_subagents", "4", "Guards this machine; on by default."},
	}, nil
}
func (f *fakeAgentCtl) Show(name string) (AgentDetail, error) {
	f.calls = append(f.calls, "Show:"+name)
	if f.showFn != nil {
		return f.showFn(name)
	}
	return AgentDetail{Name: name, Provider: "zai", Model: "glm-4.6"}, nil
}
func (f *fakeAgentCtl) Rename(oldName, newName string) (string, error) {
	f.calls = append(f.calls, fmt.Sprintf("Rename:%s/%s", oldName, newName))
	if f.renameFn != nil {
		return f.renameFn(oldName, newName)
	}
	return "renamed " + oldName + " → " + newName, nil
}
func (f *fakeAgentCtl) SetModel(name, provider, model string) (string, error) {
	f.calls = append(f.calls, fmt.Sprintf("SetModel:%s/%s/%s", name, provider, model))
	if f.modelFn != nil {
		return f.modelFn(name, provider, model)
	}
	return "set model for " + name, nil
}

func TestAgents_BareListsEmpty(t *testing.T) {
	ac := &fakeAgentCtl{rows: nil}
	m := newModel(context.Background(), Config{Agents: ac})
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	m.handleSlash("/agents")
	if len(ac.calls) != 1 || ac.calls[0] != "List" {
		t.Fatalf("List not called: %v", ac.calls)
	}
	last := m.msgs[len(m.msgs)-1].content
	if !strings.Contains(last, "no named agents") {
		t.Errorf("empty-state hint missing: %q", last)
	}
	if !strings.Contains(last, "/agents add") {
		t.Errorf("add hint missing: %q", last)
	}
}

func TestAgents_ListRenders(t *testing.T) {
	ac := &fakeAgentCtl{rows: []AgentInfo{
		{Name: "researcher", Provider: "zai", Model: "glm-4.6", Description: "web", HasSoul: true, Valid: true},
		{Name: "writer", Provider: "gpu", Model: "aeon-ultimate", Valid: true},
		{Name: "broken", Provider: "ghost", Model: "", Valid: false},
	}}
	m := newModel(context.Background(), Config{Agents: ac})
	m.Update(tea.WindowSizeMsg{Width: 140, Height: 30})
	m.handleSlash("/agents")
	last := m.msgs[len(m.msgs)-1].content
	for _, want := range []string{
		"3 named agent(s)",
		"researcher", "zai/glm-4.6", "has soul", "web",
		"writer", "gpu/aeon-ultimate",
		"broken",
	} {
		if !strings.Contains(last, want) {
			t.Errorf("listing missing %q:\n%s", want, last)
		}
	}
}

func TestAgents_Add_BasicAndWithDescription(t *testing.T) {
	ac := &fakeAgentCtl{}
	m := newModel(context.Background(), Config{Agents: ac})
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})

	m.handleSlash("/agents add researcher zai")
	if len(ac.calls) != 1 || !strings.HasPrefix(ac.calls[0], "Add:researcher/zai//") {
		t.Errorf("Add minimal not routed: %v", ac.calls)
	}

	ac.calls = nil
	m.handleSlash("/agents add writer gpu aeon-ultimate")
	if len(ac.calls) != 1 || !strings.Contains(ac.calls[0], "Add:writer/gpu/aeon-ultimate/") {
		t.Errorf("Add with model not routed: %v", ac.calls)
	}

	ac.calls = nil
	m.handleSlash("/agents add critic anthropic claude-sonnet-4 -- adversarial reviewer")
	if len(ac.calls) != 1 {
		t.Fatalf("Add with desc not invoked: %v", ac.calls)
	}
	if !strings.Contains(ac.calls[0], "critic") || !strings.Contains(ac.calls[0], "adversarial reviewer") {
		t.Errorf("description not parsed: %q", ac.calls[0])
	}
}

func TestAgents_Add_Usage(t *testing.T) {
	ac := &fakeAgentCtl{}
	m := newModel(context.Background(), Config{Agents: ac})
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	m.handleSlash("/agents add researcher")
	if len(ac.calls) != 0 {
		t.Errorf("Add should not call with missing args: %v", ac.calls)
	}
	last := m.msgs[len(m.msgs)-1].content
	if !strings.Contains(last, "usage:") || !strings.Contains(last, "<provider>") {
		t.Errorf("usage hint missing: %q", last)
	}
}

func TestAgents_SetSoul(t *testing.T) {
	ac := &fakeAgentCtl{}
	m := newModel(context.Background(), Config{Agents: ac})
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})

	m.handleSlash("/agents soul researcher You are a thorough web researcher who cites every claim")
	if len(ac.calls) != 1 {
		t.Fatalf("SetSoul not invoked: %v", ac.calls)
	}
	if !strings.Contains(ac.calls[0], "thorough web researcher") {
		t.Errorf("soul body not joined: %q", ac.calls[0])
	}
	ac.calls = nil
	m.handleSlash("/agents soul")
	if len(ac.calls) != 0 {
		t.Errorf("SetSoul called with no args: %v", ac.calls)
	}
}

func TestAgents_Show(t *testing.T) {
	ac := &fakeAgentCtl{
		showFn: func(name string) (AgentDetail, error) {
			return AgentDetail{
				Name: name, Provider: "zai", Model: "glm-4.6",
				Description: "web research", Soul: "Be thorough. Cite everything.",
			}, nil
		},
	}
	m := newModel(context.Background(), Config{Agents: ac})
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	m.handleSlash("/agents show researcher")
	last := m.msgs[len(m.msgs)-1]
	if last.role != "assistant" {
		t.Errorf("show output should be assistant msg, got role=%q", last.role)
	}
	for _, want := range []string{"researcher", "zai/glm-4.6", "web research", "--- soul ---", "Be thorough"} {
		if !strings.Contains(last.content, want) {
			t.Errorf("show missing %q:\n%s", want, last.content)
		}
	}
}

func TestAgents_Limits(t *testing.T) {
	m := newModel(context.Background(), Config{Agents: &fakeAgentCtl{}})
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	m.handleSlash("/agents limits")
	last := m.msgs[len(m.msgs)-1].content
	for _, want := range []string{"team-run limits", "Tokens per run", "max_tokens_per_run", "off", "max_concurrent_subagents"} {
		if !strings.Contains(last, want) {
			t.Errorf("/agents limits missing %q:\n%s", want, last)
		}
	}
}

func TestAgents_Remove(t *testing.T) {
	ac := &fakeAgentCtl{}
	m := newModel(context.Background(), Config{Agents: ac})
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	m.handleSlash("/agents remove researcher")
	if len(ac.calls) != 1 || ac.calls[0] != "Remove:researcher" {
		t.Errorf("Remove not routed: %v", ac.calls)
	}
}

func TestAgents_Rename(t *testing.T) {
	ac := &fakeAgentCtl{}
	m := newModel(context.Background(), Config{Agents: ac})
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	m.handleSlash("/agents rename researcher deep-researcher")
	if len(ac.calls) != 1 || ac.calls[0] != "Rename:researcher/deep-researcher" {
		t.Fatalf("Rename not routed: %v", ac.calls)
	}
	last := m.msgs[len(m.msgs)-1].content
	if !strings.Contains(last, "researcher") || !strings.Contains(last, "deep-researcher") {
		t.Errorf("ack missing names: %q", last)
	}
}

func TestAgents_Rename_Usage(t *testing.T) {
	ac := &fakeAgentCtl{}
	m := newModel(context.Background(), Config{Agents: ac})
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	m.handleSlash("/agents rename researcher")
	if len(ac.calls) != 0 {
		t.Errorf("Rename should not call with missing arg: %v", ac.calls)
	}
	last := m.msgs[len(m.msgs)-1].content
	if !strings.Contains(last, "usage:") || !strings.Contains(last, "<new>") {
		t.Errorf("usage hint missing: %q", last)
	}
}

func TestAgents_SetModel_BasicAndOverride(t *testing.T) {
	ac := &fakeAgentCtl{}
	m := newModel(context.Background(), Config{Agents: ac})
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})

	m.handleSlash("/agents model researcher zai")
	if len(ac.calls) != 1 || ac.calls[0] != "SetModel:researcher/zai/" {
		t.Errorf("2-arg SetModel not routed: %v", ac.calls)
	}

	ac.calls = nil
	m.handleSlash("/agents model researcher zai glm-4.5-air")
	if len(ac.calls) != 1 || ac.calls[0] != "SetModel:researcher/zai/glm-4.5-air" {
		t.Errorf("3-arg SetModel not routed: %v", ac.calls)
	}

	ac.calls = nil
	m.handleSlash("/agents model researcher")
	if len(ac.calls) != 0 {
		t.Errorf("should not call with missing args: %v", ac.calls)
	}
	last := m.msgs[len(m.msgs)-1].content
	if !strings.Contains(last, "usage:") {
		t.Errorf("usage hint missing: %q", last)
	}
}

func TestAgents_ModelPicker_Routing(t *testing.T) {
	ac := &fakeAgentCtl{rows: []AgentInfo{{Name: "Programmer", Provider: "", Model: ""}}}
	mc := &fakeModelCtl{infos: []ModelInfo{{Name: "zai", Model: "glm-4.6"}, {Name: "gpu", Model: "qwen"}}}
	m := newModel(context.Background(), Config{Agents: ac, Models: mc})
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})

	cmd := m.handleSlash("/agents model Programmer")
	if cmd == nil {
		t.Fatal("`/agents model <name>` should launch a picker (non-nil cmd)")
	}
	if len(ac.calls) != 0 {
		t.Errorf("picker form must not call SetModel directly: %v", ac.calls)
	}

	ac.calls = nil
	if cmd := m.handleSlash("/agents model"); cmd == nil {
		t.Fatal("bare `/agents model` should launch an agent picker (non-nil cmd)")
	}

	ac.calls = nil
	m.handleSlash("/agents model Programmer zai")
	if len(ac.calls) != 1 || ac.calls[0] != "SetModel:Programmer/zai/" {
		t.Errorf("direct form should call SetModel once: %v", ac.calls)
	}

	ac2 := &fakeAgentCtl{}
	m2 := newModel(context.Background(), Config{Agents: ac2})
	m2.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	if cmd := m2.handleSlash("/agents model Programmer"); cmd != nil {
		t.Error("no Models control → no picker cmd")
	}
}

func TestAgents_SetModel_ErrorSurfaced(t *testing.T) {
	ac := &fakeAgentCtl{
		modelFn: func(name, prov, model string) (string, error) {
			return "", fmt.Errorf("no agent named %q", name)
		},
	}
	m := newModel(context.Background(), Config{Agents: ac})
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	m.handleSlash("/agents model ghost zai")
	last := m.msgs[len(m.msgs)-1].content
	if !strings.Contains(last, "no agent named") {
		t.Errorf("error not shown: %q", last)
	}
}

func TestAgents_Add_ErrorSurfaced(t *testing.T) {
	ac := &fakeAgentCtl{
		addFn: func(name, p, m, d, s string) (string, error) {
			return "", fmt.Errorf("provider %q not configured", p)
		},
	}
	m := newModel(context.Background(), Config{Agents: ac})
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	m.handleSlash("/agents add x nope")
	last := m.msgs[len(m.msgs)-1].content
	if !strings.Contains(last, "not configured") {
		t.Errorf("error not shown: %q", last)
	}
}

func TestAgents_NoControl(t *testing.T) {
	m := newModel(context.Background(), Config{})
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	m.handleSlash("/agents")
	last := m.msgs[len(m.msgs)-1].content
	if !strings.Contains(last, "not available") {
		t.Errorf("missing 'not available' msg: %q", last)
	}
}

type fakeGoalCtl struct {
	active      bool
	loopCeiling int
	setFn       func(condition string) (firstPrompt, status string, err error)
	judgeFn     func(lastResponse string) (met bool, reason string, atCap bool, err error)
	continFn    func(reason string) string
	showFn      func() GoalStatus
	clearFn     func() string
	calls       []string
}

func (f *fakeGoalCtl) LoopCeiling() int { return f.loopCeiling }

func (f *fakeGoalCtl) Set(_ context.Context, c string) (string, string, error) {
	f.calls = append(f.calls, "Set:"+c)
	if f.setFn != nil {
		return f.setFn(c)
	}
	f.active = true
	return "[Goal] " + c, "🎯 goal set: " + c, nil
}
func (f *fakeGoalCtl) Judge(_ context.Context, last string) (bool, string, bool, error) {
	f.calls = append(f.calls, "Judge:"+last)
	if f.judgeFn != nil {
		return f.judgeFn(last)
	}
	return true, "", false, nil
}
func (f *fakeGoalCtl) Continue(reason string) string {
	f.calls = append(f.calls, "Continue:"+reason)
	if f.continFn != nil {
		return f.continFn(reason)
	}
	return "[Goal continue] " + reason
}
func (f *fakeGoalCtl) Show() GoalStatus {
	f.calls = append(f.calls, "Show")
	if f.showFn != nil {
		return f.showFn()
	}
	if !f.active {
		return GoalStatus{}
	}
	return GoalStatus{Active: true, Condition: "fake-cond", Turns: 0, MaxTurns: 20}
}
func (f *fakeGoalCtl) Active() bool { return f.active }
func (f *fakeGoalCtl) Clear() string {
	f.calls = append(f.calls, "Clear")
	f.active = false
	if f.clearFn != nil {
		return f.clearFn()
	}
	return "goal cleared"
}

func TestGoal_BareUsage(t *testing.T) {
	gc := &fakeGoalCtl{}
	m := newModel(context.Background(), Config{Goals: gc})
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	m.handleSlash("/goal")
	last := m.msgs[len(m.msgs)-1].content
	for _, want := range []string{"usage:", "/goal <condition>", "/goal show", "/goal clear"} {
		if !strings.Contains(last, want) {
			t.Errorf("usage hint missing %q:\n%s", want, last)
		}
	}
}

func TestGoal_Show(t *testing.T) {
	gc := &fakeGoalCtl{
		showFn: func() GoalStatus {
			return GoalStatus{
				Active: true, Condition: "write a test", Turns: 3, MaxTurns: 20,
				LastJudge: "missing assertion", ElapsedFmt: "45s",
			}
		},
	}
	m := newModel(context.Background(), Config{Goals: gc})
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	m.handleSlash("/goal show")
	last := m.msgs[len(m.msgs)-1].content
	for _, want := range []string{"🎯 goal: write a test", "3 / 20", "45s", "missing assertion"} {
		if !strings.Contains(last, want) {
			t.Errorf("status missing %q:\n%s", want, last)
		}
	}
}

func TestGoal_Clear(t *testing.T) {
	gc := &fakeGoalCtl{
		clearFn: func() string { return "goal cleared: write a test" },
	}
	m := newModel(context.Background(), Config{Goals: gc})
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	m.handleSlash("/goal clear")
	last := m.msgs[len(m.msgs)-1].content
	if !strings.Contains(last, "goal cleared") {
		t.Errorf("Clear ack missing: %q", last)
	}
	for _, alias := range []string{"stop", "off", "reset", "cancel"} {
		gc.calls = nil
		m.handleSlash("/goal " + alias)
		found := false
		for _, c := range gc.calls {
			if c == "Clear" {
				found = true
			}
		}
		if !found {
			t.Errorf("alias /goal %s didn't route to Clear: %v", alias, gc.calls)
		}
	}
}

func TestGoal_Set_KicksOffFirstTurn(t *testing.T) {
	gc := &fakeGoalCtl{
		setFn: func(c string) (string, string, error) {
			return "[Goal — autonomous] " + c, "🎯 goal set: " + c, nil
		},
	}
	m := newModel(context.Background(), Config{Goals: gc, Agent: nil})
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	cmd := m.handleSlash("/goal write a unit test for the new feature")
	if len(gc.calls) < 1 || gc.calls[0] != "Set:write a unit test for the new feature" {
		t.Fatalf("Set not routed correctly: %v", gc.calls)
	}
	_ = cmd
	last := ""
	for _, msg := range m.msgs {
		if strings.Contains(msg.content, "🎯 goal set") {
			last = msg.content
		}
	}
	if last == "" {
		t.Errorf("status not posted: %v", m.msgs)
	}
}

func TestGoal_Set_RefusesWhileBusy(t *testing.T) {
	gc := &fakeGoalCtl{}
	m := newModel(context.Background(), Config{Goals: gc})
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	m.busy = true
	m.handleSlash("/goal write a test")
	for _, c := range gc.calls {
		if strings.HasPrefix(c, "Set:") {
			t.Errorf("Set called while busy: %v", gc.calls)
		}
	}
	last := m.msgs[len(m.msgs)-1].content
	if !strings.Contains(last, "busy") {
		t.Errorf("busy hint missing: %q", last)
	}
}

func TestGoal_NoControl(t *testing.T) {
	m := newModel(context.Background(), Config{})
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	m.handleSlash("/goal write a test")
	last := m.msgs[len(m.msgs)-1].content
	if !strings.Contains(last, "not available") {
		t.Errorf("missing 'not available': %q", last)
	}
}

func TestIsGoalSub(t *testing.T) {
	for _, sub := range []string{"show", "status", "clear", "stop", "off", "reset", "cancel"} {
		if !isGoalSub(sub) {
			t.Errorf("isGoalSub(%q) should be true", sub)
		}
	}
	for _, notsub := range []string{"", "write", "set", "go"} {
		if isGoalSub(notsub) {
			t.Errorf("isGoalSub(%q) should be false", notsub)
		}
	}
}

func TestRenderGoalStatus(t *testing.T) {
	if got := renderGoalStatus(GoalStatus{}); !strings.Contains(got, "no goal") {
		t.Errorf("inactive: %q", got)
	}
	got := renderGoalStatus(GoalStatus{
		Active: true, Condition: "write a test", Turns: 0, MaxTurns: 20,
		ElapsedFmt: "3s",
	})
	for _, want := range []string{"write a test", "0 / 20", "3s", "(no evaluation yet)"} {
		if !strings.Contains(got, want) {
			t.Errorf("active-no-judge missing %q:\n%s", want, got)
		}
	}
	got = renderGoalStatus(GoalStatus{
		Active: true, Condition: "x", Turns: 5, MaxTurns: 20,
		LastJudge: "missing imports", ElapsedFmt: "1m",
	})
	if !strings.Contains(got, "missing imports") {
		t.Errorf("judge not shown: %q", got)
	}
}

func TestIsResearchSub(t *testing.T) {
	for _, sub := range []string{"history", "list", "show", "replay", "delete", "rm"} {
		if !isResearchSub(sub) {
			t.Errorf("isResearchSub(%q) should be true", sub)
		}
	}
	for _, notsub := range []string{"", "nuke", "what", "search"} {
		if isResearchSub(notsub) {
			t.Errorf("isResearchSub(%q) should be false", notsub)
		}
	}
}

type fakeClarifyError struct {
	original string
	qs       []string
}

func (e *fakeClarifyError) Error() string              { return "clarify needed" }
func (e *fakeClarifyError) ClarifyQuestions() []string { return e.qs }
func (e *fakeClarifyError) ClarifyOriginal() string    { return e.original }

func TestResearch_ClarifyPausesAndPrompts(t *testing.T) {
	rc := &fakeResearchCtl{
		researchFn: func(q string) (string, error) {
			return "", &fakeClarifyError{
				original: q,
				qs:       []string{"What angle — price or strategy?", "Which timeframe?"},
			}
		},
	}
	m := newModel(context.Background(), Config{Research: rc})
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	cmd := m.handleSlash("/research nvidia stock")
	if cmd == nil {
		t.Fatal("/research <q> should return a tea.Cmd (the async runner)")
	}
	msg := cmd()
	m.Update(msg)
	if m.busy {
		t.Error("busy should be false after clarify (it's a pause, not running)")
	}
	if m.pendingClarify == nil {
		t.Fatal("pendingClarify not set")
	}
	if m.pendingClarify.Original != "nvidia stock" {
		t.Errorf("Original lost: %q", m.pendingClarify.Original)
	}
	if len(m.pendingClarify.Questions) != 2 {
		t.Errorf("want 2 questions, got %v", m.pendingClarify.Questions)
	}
	last := m.msgs[len(m.msgs)-1]
	if last.role != "assistant" {
		t.Errorf("clarify prompt should land as assistant msg, got role=%q", last.role)
	}
	if !strings.Contains(last.content, "What angle — price or strategy?") {
		t.Errorf("question 1 missing from clarify prompt: %q", last.content)
	}
	if !strings.Contains(last.content, "Which timeframe?") {
		t.Errorf("question 2 missing: %q", last.content)
	}
	if !strings.Contains(last.content, "/cancel-clarify") {
		t.Errorf("escape hatch (cancel-clarify) missing from prompt: %q", last.content)
	}
}

func TestResearch_ClarifyAnswerResumesResearch(t *testing.T) {
	rc := &fakeResearchCtl{
		researchFn: func(q string) (string, error) {
			return "", &fakeClarifyError{original: q, qs: []string{"What angle?"}}
		},
	}
	m := newModel(context.Background(), Config{Research: rc})
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})

	cmd := m.handleSlash("/research nvidia stock")
	msg := cmd()
	m.Update(msg)
	if m.pendingClarify == nil {
		t.Fatal("setup: expected pendingClarify after first pass")
	}

	m.ta.SetValue("latest closing price and Q3 earnings")
	cmd2 := m.submit()
	if cmd2 == nil {
		t.Fatal("answer submit should return a tea.Cmd")
	}
	if m.pendingClarify != nil {
		t.Error("pendingClarify should clear once answered")
	}
	if !m.busy {
		t.Error("busy should be true while research-after-clarify runs")
	}
	cmd2()
	found := false
	for _, c := range rc.calls {
		if strings.HasPrefix(c, "ResearchAfterClarify:") {
			found = true
			if !strings.Contains(c, "nvidia stock") {
				t.Errorf("original lost in enrichment: %q", c)
			}
			if !strings.Contains(c, "latest closing price") {
				t.Errorf("answer lost in enrichment: %q", c)
			}
		}
	}
	if !found {
		t.Errorf("ResearchAfterClarify never called: %v", rc.calls)
	}
}

func TestResearch_CancelClarify(t *testing.T) {
	rc := &fakeResearchCtl{
		researchFn: func(q string) (string, error) {
			return "", &fakeClarifyError{original: q, qs: []string{"What angle?"}}
		},
	}
	m := newModel(context.Background(), Config{Research: rc})
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})

	cmd := m.handleSlash("/research nvidia stock")
	m.Update(cmd())
	if m.pendingClarify == nil {
		t.Fatal("setup: expected pendingClarify")
	}

	m.handleSlash("/cancel-clarify")
	if m.pendingClarify != nil {
		t.Error("pendingClarify should be nil after /cancel-clarify")
	}
	m.handleSlash("/cancel-clarify")
	last := m.msgs[len(m.msgs)-1].content
	if !strings.Contains(last, "no clarification") {
		t.Errorf("missing 'no clarification' message: %q", last)
	}
}

func TestResearch_BangSkipsClarify(t *testing.T) {
	rc := &fakeResearchCtl{}
	m := newModel(context.Background(), Config{Research: rc})
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	cmd := m.handleSlash("/research! nvidia stock")
	if cmd == nil {
		t.Fatal("/research! should return a cmd")
	}
	cmd()
	if len(rc.calls) != 1 || !strings.HasPrefix(rc.calls[0], "ResearchAfterClarify:") {
		t.Errorf("/research! should go to ResearchAfterClarify directly: %v", rc.calls)
	}
	if !strings.Contains(rc.calls[0], "nvidia stock") {
		t.Errorf("question lost: %v", rc.calls)
	}
}

func TestResearch_NewQueryDropsPendingClarify(t *testing.T) {
	rc := &fakeResearchCtl{
		researchFn: func(q string) (string, error) {
			if q == "nvidia stock" {
				return "", &fakeClarifyError{original: q, qs: []string{"What angle?"}}
			}
			return "report for " + q, nil
		},
	}
	m := newModel(context.Background(), Config{Research: rc})
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	m.Update(m.handleSlash("/research nvidia stock")())
	if m.pendingClarify == nil {
		t.Fatal("setup: pendingClarify expected")
	}
	cmd := m.handleSlash("/research what is graphiti")
	if cmd == nil {
		t.Fatal("new /research while pending should still dispatch")
	}
	if m.pendingClarify != nil {
		t.Error("starting a new /research should drop the prior pending state")
	}
}

func TestResearch_PendingClarifyDoesNotBlockSubcommands(t *testing.T) {
	rc := &fakeResearchCtl{
		researchFn: func(q string) (string, error) {
			return "", &fakeClarifyError{original: q, qs: []string{"?"}}
		},
	}
	m := newModel(context.Background(), Config{Research: rc})
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	m.Update(m.handleSlash("/research nvidia stock")())
	if m.pendingClarify == nil {
		t.Fatal("setup: pendingClarify expected")
	}
	m.handleSlash("/research history")
	historyCalled := false
	for _, c := range rc.calls {
		if strings.HasPrefix(c, "History:") {
			historyCalled = true
		}
	}
	if !historyCalled {
		t.Errorf("/research history should work even while clarify pending: %v", rc.calls)
	}
}

type fakeReviewCtl struct {
	calls  []string
	report string
	err    error
}

func (f *fakeReviewCtl) Review(_ context.Context, planPath string, roles []string) (string, error) {
	f.calls = append(f.calls, "Review:"+planPath+"|"+strings.Join(roles, ","))
	return f.report, f.err
}

func TestReview_BareUsage(t *testing.T) {
	rc := &fakeReviewCtl{}
	m := newModel(context.Background(), Config{Review: rc})
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	m.handleSlash("/review")
	last := m.msgs[len(m.msgs)-1].content
	for _, want := range []string{"usage:", "/review <plan.md>", "subset"} {
		if !strings.Contains(last, want) {
			t.Errorf("usage hint missing %q:\n%s", want, last)
		}
	}
	if len(rc.calls) != 0 {
		t.Errorf("bare /review should not call Review; got %v", rc.calls)
	}
}

func TestReview_PathOnly_RunsAllReviewers(t *testing.T) {
	rc := &fakeReviewCtl{report: "## GSTACK REVIEW REPORT\n\n### CEO Review\nok"}
	m := newModel(context.Background(), Config{Review: rc})
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	m.handleSlash("/review plan.md")
	if len(rc.calls) != 1 || rc.calls[0] != "Review:plan.md|" {
		t.Errorf("expected single Review:plan.md| call, got %v", rc.calls)
	}
	last := m.msgs[len(m.msgs)-1].content
	if !strings.Contains(last, "GSTACK REVIEW REPORT") {
		t.Errorf("report not echoed to chat:\n%s", last)
	}
}

func TestReview_SubsetCSV(t *testing.T) {
	rc := &fakeReviewCtl{report: "done"}
	m := newModel(context.Background(), Config{Review: rc})
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	m.handleSlash("/review plan.md ceo,eng")
	if len(rc.calls) != 1 {
		t.Fatalf("expected 1 Review call, got %v", rc.calls)
	}
	if rc.calls[0] != "Review:plan.md|ceo,eng" {
		t.Errorf("subset CSV not forwarded correctly: %q", rc.calls[0])
	}
}

func TestReview_ErrorSurfaces(t *testing.T) {
	rc := &fakeReviewCtl{err: errors.New("plan file is empty")}
	m := newModel(context.Background(), Config{Review: rc})
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	m.handleSlash("/review empty.md")
	last := m.msgs[len(m.msgs)-1].content
	if !strings.Contains(last, "plan file is empty") {
		t.Errorf("error not surfaced: %s", last)
	}
}

func TestReview_NoControlIsFriendly(t *testing.T) {
	m := newModel(context.Background(), Config{})
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	m.handleSlash("/review plan.md")
	last := m.msgs[len(m.msgs)-1].content
	if !strings.Contains(last, "not available") {
		t.Errorf("no-control message missing: %s", last)
	}
}

func TestHelpIndex_IncludesReviewCategory(t *testing.T) {
	plain, _ := renderHelpIndex()
	if !strings.Contains(plain, "review") {
		t.Errorf("help index missing review category:\n%s", plain)
	}
}

func newPickerModel(t *testing.T, p *listPicker) *model {
	t.Helper()
	m := newModel(context.Background(), Config{})
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	m.picker = p
	return m
}

func TestListPicker_DownUpNavigation(t *testing.T) {
	p := &listPicker{
		title: "x",
		items: []string{"a", "b", "c"},
	}
	m := newPickerModel(t, p)

	m.handlePickerKey(tea.KeyMsg{Type: tea.KeyDown})
	if p.selected != 1 {
		t.Errorf("down → selected=%d want 1", p.selected)
	}
	m.handlePickerKey(tea.KeyMsg{Type: tea.KeyDown})
	m.handlePickerKey(tea.KeyMsg{Type: tea.KeyDown})
	if p.selected != 0 {
		t.Errorf("down wrap → selected=%d want 0", p.selected)
	}
	m.handlePickerKey(tea.KeyMsg{Type: tea.KeyUp})
	if p.selected != 2 {
		t.Errorf("up wrap → selected=%d want 2", p.selected)
	}
	m.handlePickerKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'j'}})
	if p.selected != 0 {
		t.Errorf("j (down wrap) → selected=%d want 0", p.selected)
	}
	m.handlePickerKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'k'}})
	if p.selected != 2 {
		t.Errorf("k (up wrap) → selected=%d want 2", p.selected)
	}
}

func TestListPicker_EnterCallsOnSelect(t *testing.T) {
	var chose string
	p := &listPicker{
		title:    "x",
		items:    []string{"glm-4.6", "glm-5.1", "glm-5-turbo"},
		selected: 1,
		onSelect: func(choice string) tea.Cmd {
			chose = choice
			return func() tea.Msg { return sysChatMsg{text: "picked " + choice} }
		},
	}
	m := newPickerModel(t, p)
	cmd := m.handlePickerKey(tea.KeyMsg{Type: tea.KeyEnter})
	if chose != "glm-5.1" {
		t.Errorf("onSelect should fire with selected item; got %q", chose)
	}
	if m.picker != nil {
		t.Error("picker should be cleared after Enter")
	}
	if cmd == nil {
		t.Error("Enter should return the cmd from onSelect")
	}
}

func TestListPicker_EscCancels(t *testing.T) {
	cancelFired := false
	p := &listPicker{
		title:    "x",
		items:    []string{"a"},
		onSelect: func(string) tea.Cmd { t.Error("onSelect must NOT fire on Esc"); return nil },
		onCancel: func() tea.Cmd {
			cancelFired = true
			return nil
		},
	}
	m := newPickerModel(t, p)
	m.handlePickerKey(tea.KeyMsg{Type: tea.KeyEsc})
	if m.picker != nil {
		t.Error("picker should be cleared after Esc")
	}
	if !cancelFired {
		t.Error("onCancel should have fired on Esc")
	}
}

func TestListPicker_KeysRoutedOnlyWhenActive(t *testing.T) {
	m := newModel(context.Background(), Config{})
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	cmd := m.handlePickerKey(tea.KeyMsg{Type: tea.KeyDown})
	if cmd != nil {
		t.Error("handlePickerKey with nil picker should be a no-op")
	}
	if m.picker != nil {
		t.Error("nil picker should stay nil")
	}
}

func TestPickerStartMsg_ActivatesPicker(t *testing.T) {
	m := newModel(context.Background(), Config{})
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	p := &listPicker{title: "x", items: []string{"a", "b"}}
	m.Update(pickerStartMsg{picker: p})
	if m.picker != p {
		t.Error("pickerStartMsg should set m.picker to the dispatched picker")
	}
}

func TestWhoami_PrintsRuntimeTruth(t *testing.T) {
	m := newModel(context.Background(), Config{
		AgentID: "main",
		Backend: "vllm",
		Model:   "glm-5.1",
	})
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	m.handleSlash("/whoami")
	last := m.msgs[len(m.msgs)-1].content
	for _, want := range []string{"main", "vllm", "glm-5.1"} {
		if !strings.Contains(last, want) {
			t.Errorf("/whoami output missing %q:\n%s", want, last)
		}
	}
	if strings.Contains(strings.ToLower(last), "endpoint") {
		t.Errorf("/whoami should NOT mention endpoint (secret-adjacent field): %s", last)
	}
}

func TestWhoami_Alias(t *testing.T) {
	m := newModel(context.Background(), Config{AgentID: "main", Backend: "vllm", Model: "glm-4.6"})
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	m.handleSlash("/who")
	last := m.msgs[len(m.msgs)-1].content
	if !strings.Contains(last, "glm-4.6") {
		t.Errorf("/who alias broken:\n%s", last)
	}
}

func TestRenderPicker_HighlightsSelected(t *testing.T) {
	p := &listPicker{
		title:    "Pick model",
		items:    []string{"glm-4.6", "glm-5.1"},
		selected: 1,
	}
	m := newPickerModel(t, p)
	out := stripANSI(m.renderPicker())
	if !strings.Contains(out, "▶ glm-5.1") {
		t.Errorf("selected item should be marked with '▶ '; got:\n%s", out)
	}
	if strings.Contains(out, "▶ glm-4.6") {
		t.Errorf("non-selected item should NOT be marked; got:\n%s", out)
	}
	if !strings.Contains(out, "Pick model") {
		t.Errorf("picker should render its title; got:\n%s", out)
	}
}

type fakeIMessage struct {
	list        []string
	allowCalls  []string
	denyCalls   []string
	clearCalls  int
	allowErr    error
	responderOn bool
	setCalls    []bool
	passive     bool
	perms       *fakePerms
}

func (f *fakeIMessage) Passive() bool { return f.passive }
func (f *fakeIMessage) SetPassive(on bool) (string, error) {
	f.passive, f.responderOn = on, true
	return "imessage responder ON", nil
}

func (f *fakeIMessage) ResponderOn() bool { return f.responderOn }
func (f *fakeIMessage) SetResponder(on bool) (string, error) {
	f.setCalls = append(f.setCalls, on)
	f.responderOn = on
	if on {
		return "imessage responder ON", nil
	}
	return "imessage responder OFF", nil
}
func (f *fakeIMessage) Perms() PermissionControl {
	if f.perms == nil {
		return nil
	}
	return f.perms
}

type fakePerms struct {
	modes    map[string]string
	setCalls []string
}

func (p *fakePerms) Permissions() []PermissionInfo {
	return []PermissionInfo{{Category: "exec", Mode: p.modes["exec"], Desc: "run commands"}}
}
func (p *fakePerms) SetPermission(cat, mode string) (bool, error) {
	if cat != "exec" && cat != "write" && cat != "destructive" && cat != "web" && cat != "send" {
		return false, nil
	}
	if p.modes == nil {
		p.modes = map[string]string{}
	}
	p.modes[cat] = mode
	p.setCalls = append(p.setCalls, cat+"="+mode)
	return true, nil
}

type rowPerms []PermissionInfo

func (p rowPerms) Permissions() []PermissionInfo            { return p }
func (rowPerms) SetPermission(string, string) (bool, error) { return false, nil }

func TestRenderPermissions_MarksNew(t *testing.T) {
	rows := rowPerms{
		{Category: "exec", Mode: "allow", Desc: "run commands"},
		{Category: "egress", Mode: "ask", Desc: "send sensitive results", New: true},
	}
	plain, styled := renderPermissionsFor(rows, "Permissions", "/permissions")
	for _, want := range []string{"egress       ask (new)    send sensitive results", "(new) = added by an update", "/permissions set <category> <mode> to choose"} {
		if !strings.Contains(plain, want) {
			t.Errorf("plain view lacks %q:\n%s", want, plain)
		}
	}
	if !strings.Contains(styled, "ask (new)") {
		t.Errorf("styled view lacks the mark:\n%s", styled)
	}
	rows[1].New = false
	if plain, _ = renderPermissionsFor(rows, "Permissions", "/permissions"); strings.Contains(plain, "(new)") {
		t.Errorf("no new category, yet:\n%s", plain)
	}
}

func TestApplyEvent_SkipsCrossAgentAndBus(t *testing.T) {
	m := newModel(context.Background(), Config{})
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})

	base := len(m.feedLines)
	m.applyEvent(agent.Event{Kind: agent.EventToolCall, Agent: "writer", Tool: "os_write"})
	m.applyEvent(agent.Event{Kind: agent.EventBus, Agent: "researcher", Text: "→ writer: hi"})
	if len(m.feedLines) != base {
		t.Fatalf("cross-agent/bus events must not append to the TUI feed: +%d", len(m.feedLines)-base)
	}
	m.applyEvent(agent.Event{Kind: agent.EventTurnStart})
	if len(m.feedLines) != base+1 {
		t.Fatalf("a primary-agent event should append one feed line, got +%d", len(m.feedLines)-base)
	}
}

func TestApplyEvent_RecordsUsageWithTheTurnTrace(t *testing.T) {
	var got string
	m := newModel(context.Background(), Config{RecordUsage: func(in, out int, traceID string) {
		got = fmt.Sprintf("%d/%d/%s", in, out, traceID)
	}})
	m.applyEvent(agent.Event{Kind: agent.EventUsage, TraceID: "trace-9", PromptTokens: 12, CompletionTokens: 5})
	if got != "12/5/trace-9" {
		t.Fatalf("RecordUsage got %q, want 12/5/trace-9", got)
	}
}

func TestApplyTeamEvent_ShowsBudgetTermination(t *testing.T) {
	m := newModel(context.Background(), Config{})
	st := orchestra.BudgetStatus{RunID: 2, TerminationReason: "wall time limit exceeded"}
	m.applyTeamEvent(TeamEvent{AgentID: "main", Event: agent.Event{
		Kind: agent.EventTeamBudget, Text: st.String(), TeamBudget: &st,
	}})
	if len(m.feedLines) == 0 || !strings.Contains(stripANSI(m.feedLines[len(m.feedLines)-1]), "wall time limit exceeded") {
		t.Fatalf("budget termination was not shown in TUI feed: %v", m.feedLines)
	}
}

type fakeTailscale struct {
	st         TailscaleStatus
	serveErr   error
	serveURL   string
	serveCalls int
	unCalls    int
}

func (f *fakeTailscale) Status() (TailscaleStatus, error) { return f.st, nil }
func (f *fakeTailscale) Serve() (string, error) {
	f.serveCalls++
	if f.serveErr != nil {
		return "", f.serveErr
	}
	return f.serveURL, nil
}
func (f *fakeTailscale) Unserve() error { f.unCalls++; return nil }

type fakeQuality struct {
	cur      string
	setCalls []string
	clears   int
	setErr   error
}

func (f *fakeQuality) Current() string { return f.cur }
func (f *fakeQuality) Set(kind, model, endpoint string) (string, error) {
	f.setCalls = append(f.setCalls, kind+"|"+model+"|"+endpoint)
	if f.setErr != nil {
		return "", f.setErr
	}
	return "Quality model set → " + kind + " " + model, nil
}
func (f *fakeQuality) Clear() error { f.clears++; return nil }

func TestSlash_EvalModel(t *testing.T) {
	fq := &fakeQuality{cur: "Quality model: default — the planner grades its own answers"}
	m := newModel(context.Background(), Config{Quality: fq})
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})

	m.handleSlash("/eval model")
	if last := m.msgs[len(m.msgs)-1].content; !strings.Contains(last, "grades its own answers") {
		t.Errorf("bare /eval model should show Current(); got:\n%s", last)
	}

	m.handleSlash("/eval model set anthropic claude-opus-4-8")
	if len(fq.setCalls) != 1 || fq.setCalls[0] != "anthropic|claude-opus-4-8|" {
		t.Fatalf("/eval model set should route kind+model: %v", fq.setCalls)
	}

	m.handleSlash("/eval model set zai glm-4.6 https://api.z.ai/x")
	if fq.setCalls[len(fq.setCalls)-1] != "zai|glm-4.6|https://api.z.ai/x" {
		t.Fatalf("/eval model set should pass the optional endpoint: %v", fq.setCalls)
	}

	m.handleSlash("/eval model clear")
	if fq.clears != 1 {
		t.Fatalf("/eval model clear should call Clear once: %d", fq.clears)
	}

	before := len(fq.setCalls)
	m.handleSlash("/eval model set anthropic")
	if len(fq.setCalls) != before {
		t.Error("/eval model set with a missing model must not call Set")
	}
	if last := m.msgs[len(m.msgs)-1].content; !strings.Contains(last, "usage: /eval model set") {
		t.Errorf("missing model should show usage: %q", last)
	}

	m.handleSlash("/judge set anthropic x")
	if last := m.msgs[len(m.msgs)-1].content; !strings.Contains(last, "isn't available") && !strings.Contains(last, "usage: /judge") {
		t.Errorf("/judge set should not reach the Quality model: %q", last)
	}
	if len(fq.setCalls) != before {
		t.Error("/judge set must not call the Quality model's Set")
	}

	m2 := newModel(context.Background(), Config{})
	m2.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	m2.handleSlash("/eval model")
	if last := m2.msgs[len(m2.msgs)-1].content; !strings.Contains(last, "isn't available") {
		t.Errorf("nil Quality should say so: %q", last)
	}
}

func TestSlash_Tailscale(t *testing.T) {
	ft := &fakeTailscale{st: TailscaleStatus{Installed: true, LoggedIn: true, DNSName: "host.ts.net", URL: "https://host.ts.net/"}, serveURL: "https://host.ts.net/"}
	m := newModel(context.Background(), Config{Tailscale: ft})
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	m.handleSlash("/tailscale serve")
	if ft.serveCalls != 1 {
		t.Fatalf("/tailscale serve should call Serve once: %d", ft.serveCalls)
	}
	if last := m.msgs[len(m.msgs)-1].content; !strings.Contains(last, "https://host.ts.net/") {
		t.Errorf("serve should echo the tailnet URL; got:\n%s", last)
	}

	m.handleSlash("/tailscale serve off")
	if ft.unCalls != 1 {
		t.Fatalf("/tailscale serve off should call Unserve once: %d", ft.unCalls)
	}

	ft2 := &fakeTailscale{st: TailscaleStatus{Installed: true, LoggedIn: false, State: "Stopped"}}
	m2 := newModel(context.Background(), Config{Tailscale: ft2})
	m2.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	m2.handleSlash("/tailscale status")
	if last := m2.msgs[len(m2.msgs)-1].content; !strings.Contains(last, "not connected") {
		t.Errorf("status should guide when disconnected; got:\n%s", last)
	}

	m3 := newModel(context.Background(), Config{})
	m3.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	m3.handleSlash("/tailscale serve")
	if last := m3.msgs[len(m3.msgs)-1].content; !strings.Contains(last, "not available") {
		t.Errorf("nil tailscale control should report unavailable; got:\n%s", last)
	}
}

type fakeRelay struct {
	perms       *fakePerms
	operatorSet bool
}

func (f *fakeRelay) Enable() error                          { return nil }
func (f *fakeRelay) Disable() error                         { return nil }
func (f *fakeRelay) Status() (bool, bool, bool)             { return false, f.operatorSet, false }
func (f *fakeRelay) SetOperator(string) error               { f.operatorSet = true; return nil }
func (f *fakeRelay) SetExec(bool) error                     { return nil }
func (f *fakeRelay) SetApprovalTimeout(time.Duration) error { return nil }
func (f *fakeRelay) ApprovalTimeout() time.Duration         { return 10 * time.Minute }

func (f *fakeRelay) Perms() PermissionControl {
	if f.perms == nil {
		return nil
	}
	return f.perms
}

func TestSlash_RelayPermissions(t *testing.T) {
	fr := &fakeRelay{perms: &fakePerms{modes: map[string]string{"exec": "ask"}}}
	m := newModel(context.Background(), Config{Relay: fr})
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})

	m.handleSlash("/relay permissions set exec allow")
	if len(fr.perms.setCalls) != 1 || fr.perms.setCalls[0] != "exec=allow" {
		t.Fatalf("set should route to SetPermission: %v", fr.perms.setCalls)
	}
	m.handleSlash("/relay permissions")
	last := m.msgs[len(m.msgs)-1].content
	if !strings.Contains(last, "Discord relay permissions") {
		t.Errorf("bare /relay permissions should render the table; got:\n%s", last)
	}

	m2 := newModel(context.Background(), Config{Relay: &fakeRelay{}})
	m2.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	m2.handleSlash("/relay permissions")
	if last := m2.msgs[len(m2.msgs)-1].content; !strings.Contains(last, "unavailable") {
		t.Errorf("nil perms should report unavailable, got %q", last)
	}
}

func (f *fakeIMessage) AllowList() []string { return f.list }
func (f *fakeIMessage) Allow(h string) (string, bool, error) {
	f.allowCalls = append(f.allowCalls, h)
	if f.allowErr != nil {
		return "", false, f.allowErr
	}
	norm := strings.ToLower(strings.TrimSpace(h))
	f.list = append(f.list, norm)
	return norm, true, nil
}
func (f *fakeIMessage) Deny(h string) (string, bool, error) {
	f.denyCalls = append(f.denyCalls, h)
	return strings.ToLower(strings.TrimSpace(h)), true, nil
}
func (f *fakeIMessage) Clear() (int, error) {
	f.clearCalls++
	n := len(f.list)
	f.list = nil
	return n, nil
}

func TestSlash_IMessageListEmptyShowsDenyByDefault(t *testing.T) {
	fi := &fakeIMessage{}
	m := newModel(context.Background(), Config{IMessage: fi})
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})

	m.handleSlash("/imessage")
	last := m.msgs[len(m.msgs)-1].content
	if !strings.Contains(strings.ToLower(last), "deny-by-default") || !strings.Contains(last, "empty") {
		t.Errorf("empty allowlist must render a deny-by-default notice; got:\n%s", last)
	}
}

func TestSlash_IMessageResponderToggle(t *testing.T) {
	fi := &fakeIMessage{}
	m := newModel(context.Background(), Config{IMessage: fi})
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})

	m.handleSlash("/imessage on")
	if len(fi.setCalls) != 1 || fi.setCalls[0] != true || !fi.responderOn {
		t.Fatalf("/imessage on should turn the responder on: calls=%v on=%v", fi.setCalls, fi.responderOn)
	}
	m.handleSlash("/imessage off")
	if len(fi.setCalls) != 2 || fi.setCalls[1] != false || fi.responderOn {
		t.Fatalf("/imessage off should turn it off: calls=%v on=%v", fi.setCalls, fi.responderOn)
	}
	fi.responderOn = true
	m.handleSlash("/imessage list")
	last := m.msgs[len(m.msgs)-1].content
	if !strings.Contains(strings.ToLower(last), "responder: on") {
		t.Errorf("list should show responder ON state; got:\n%s", last)
	}
	m.handleSlash("/imessage passive")
	m.handleSlash("/imessage list")
	if !fi.passive || !strings.Contains(m.msgs[len(m.msgs)-1].content, "passive") {
		t.Errorf("/imessage passive should set and show passive; got:\n%s", m.msgs[len(m.msgs)-1].content)
	}
	m.handleSlash("/imessage respond")
	if fi.passive {
		t.Error("/imessage respond should clear passive")
	}
}

func TestSlash_IMessagePermissions(t *testing.T) {
	fi := &fakeIMessage{perms: &fakePerms{modes: map[string]string{"exec": "deny"}}}
	m := newModel(context.Background(), Config{IMessage: fi})
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})

	m.handleSlash("/imessage permissions set exec allow")
	if len(fi.perms.setCalls) != 1 || fi.perms.setCalls[0] != "exec=allow" {
		t.Fatalf("set should route to SetPermission: %v", fi.perms.setCalls)
	}
	m.handleSlash("/imessage permissions")
	last := m.msgs[len(m.msgs)-1].content
	if !strings.Contains(last, "iMessage permissions") {
		t.Errorf("bare /imessage permissions should render the table; got:\n%s", last)
	}

	m2 := newModel(context.Background(), Config{IMessage: &fakeIMessage{}})
	m2.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	m2.handleSlash("/imessage permissions")
	if last := m2.msgs[len(m2.msgs)-1].content; !strings.Contains(last, "unavailable") {
		t.Errorf("nil perms should report unavailable, got %q", last)
	}
}

func TestSlash_IMessageListShowsHandles(t *testing.T) {
	fi := &fakeIMessage{list: []string{"+15551234567", "boss@work.com"}}
	m := newModel(context.Background(), Config{IMessage: fi})
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})

	m.handleSlash("/imessage list")
	last := m.msgs[len(m.msgs)-1].content
	if !strings.Contains(last, "+15551234567") || !strings.Contains(last, "boss@work.com") {
		t.Errorf("list output should include both handles; got:\n%s", last)
	}
}

func TestSlash_IMessageAllowDenyClear(t *testing.T) {
	fi := &fakeIMessage{}
	m := newModel(context.Background(), Config{IMessage: fi})
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})

	m.handleSlash("/imessage allow boss@work.com")
	if len(fi.allowCalls) != 1 || fi.allowCalls[0] != "boss@work.com" {
		t.Fatalf("allow not routed; calls=%v", fi.allowCalls)
	}
	m.handleSlash("/imsg deny boss@work.com")
	if len(fi.denyCalls) != 1 || fi.denyCalls[0] != "boss@work.com" {
		t.Fatalf("deny not routed; calls=%v", fi.denyCalls)
	}
	m.handleSlash("/imessage clear")
	if fi.clearCalls != 1 {
		t.Fatalf("clear not routed; got %d", fi.clearCalls)
	}
}

func TestSlash_IMessageAllowRequiresArg(t *testing.T) {
	fi := &fakeIMessage{}
	m := newModel(context.Background(), Config{IMessage: fi})
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})

	m.handleSlash("/imessage allow")
	if len(fi.allowCalls) != 0 {
		t.Errorf("bare allow must not call the control; calls=%v", fi.allowCalls)
	}
	last := m.msgs[len(m.msgs)-1].content
	if !strings.Contains(last, "usage") {
		t.Errorf("expected usage hint; got:\n%s", last)
	}
}

func TestSlash_IMessageAllowError(t *testing.T) {
	fi := &fakeIMessage{allowErr: errors.New("not a usable handle")}
	m := newModel(context.Background(), Config{IMessage: fi})
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})

	m.handleSlash("/imessage allow garbage")
	last := m.msgs[len(m.msgs)-1].content
	if !strings.Contains(last, "not a usable handle") {
		t.Errorf("control error should surface; got:\n%s", last)
	}
}

func TestSlash_IMessageUnavailable(t *testing.T) {
	m := newModel(context.Background(), Config{})
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})

	m.handleSlash("/imessage list")
	last := m.msgs[len(m.msgs)-1].content
	if !strings.Contains(last, "not available") {
		t.Errorf("expected unavailable notice; got:\n%s", last)
	}
}

func TestModel_NoDoublePostOnTrailingAssistantEvent(t *testing.T) {
	m := newModel(context.Background(), Config{})
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})

	m.Update(turnDoneMsg{res: &agent.TurnResult{Response: "the answer"}})
	m.Update(eventMsg(agent.Event{Kind: agent.EventAssistant, Text: "the answer"}))

	got := countAssistantBubbles(m.msgs)
	if got != 1 {
		t.Errorf("expected exactly 1 assistant bubble, got %d: %+v", got, m.msgs)
	}
}

func TestModel_StreamingRendersThenSealsNoDouble(t *testing.T) {
	m := newModel(context.Background(), Config{})
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})

	m.Update(eventMsg(agent.Event{Kind: agent.EventToken, Text: "hel"}))
	m.Update(eventMsg(agent.Event{Kind: agent.EventToken, Text: "lo"}))
	m.Update(turnDoneMsg{res: &agent.TurnResult{Response: "hello"}})
	m.Update(eventMsg(agent.Event{Kind: agent.EventAssistant, Text: "hello"}))

	if got := countAssistantBubbles(m.msgs); got != 1 {
		t.Fatalf("expected exactly 1 assistant bubble, got %d: %+v", got, m.msgs)
	}
	last := m.msgs[len(m.msgs)-1]
	if last.role != "assistant" || last.content != "hello" {
		t.Errorf("final bubble = %q (role %q), want %q", last.content, last.role, "hello")
	}

	m.assistantSealed = true
	m.ta.SetValue("next question")
	_ = m.submit()
	if m.assistantSealed {
		t.Error("submit() must clear the seal so the next turn can stream")
	}
}

func countAssistantBubbles(msgs []chatMsg) int {
	n := 0
	for _, msg := range msgs {
		if msg.role == "assistant" {
			n++
		}
	}
	return n
}
