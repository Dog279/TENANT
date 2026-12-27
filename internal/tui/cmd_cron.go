package tui

import (
	"cmp"
	"errors"
	"fmt"
	"strings"
	"tenant/internal/cmdreg"
	"unicode"

	tea "github.com/charmbracelet/bubbletea"
)

func slashCron(m *model, line string) tea.Cmd {
	_, _, arg := slashParts(line)
	if m.cfg.Cron == nil {
		m.sysChat("cron scheduling not available in this session")
		return nil
	}
	fields := strings.Fields(arg)
	sub, rest := "", ""
	if len(fields) > 0 {
		sub = strings.ToLower(fields[0])
		rest = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(arg), fields[0]))
	}
	switch sub {
	case "", "list", "status":
		m.sysChatStyled(m.renderCronList())
	case "add", "new":
		specPart, prompt, ok := strings.Cut(rest, "|")
		addSpec, perr := parseCronAdd(specPart)
		prompt = strings.TrimSpace(prompt)
		if perr != nil || !ok || addSpec.Spec == "" || prompt == "" {
			m.sysChat("usage: /cron add [shell|exec] [on=<machine>] [tz=<zone>] <schedule> | <payload>\n" +
				"  e.g. /cron add 0 9 * * 1-5 | run the test suite and summarize failures\n" +
				"  e.g. /cron add @every 30m | check the build status\n" +
				"  e.g. /cron add shell @daily | go test ./...        (DANGEROUS, needs cron-exec)\n" +
				"  e.g. /cron add on=web1 @daily | df -h /                (a command on a fleet machine, needs cron-exec)\n" +
				"  e.g. /cron add exec tz=America/New_York 0 8 * * * | clean up temp files")
			return nil
		}
		addSpec.Prompt = prompt
		j, err := m.cfg.Cron.Add(addSpec)
		if err != nil {
			m.sysChat("cron: " + err.Error())
		} else {
			m.sysChat(fmt.Sprintf("cron: scheduled %s [%s] (%s) — next run %s", j.ID, cronMode(j), j.Spec, cronDash(j.NextRun)))
		}
	case "rm", "remove", "del", "delete":
		if rest == "" {
			m.sysChat("usage: /cron rm <id>")
			return nil
		}
		removed, err := m.cfg.Cron.Remove(rest)
		switch {
		case err != nil:
			m.sysChat("cron: " + err.Error())
		case !removed:
			m.sysChat("cron: no job with id " + rest)
		default:
			m.sysChat("cron: removed " + rest)
		}
	case "enable", "disable":
		if rest == "" {
			m.sysChat("usage: /cron " + sub + " <id>")
			return nil
		}
		on := sub == "enable"
		j, changed, err := m.cfg.Cron.SetEnabled(rest, on)
		switch {
		case err != nil:
			m.sysChat("cron: " + err.Error())
		case !changed:
			m.sysChat("cron: no change for " + rest + " (not found or already " + sub + "d)")
		case on:
			m.sysChat(fmt.Sprintf("cron: enabled %s — next run %s", j.ID, cronDash(j.NextRun)))
		default:
			m.sysChat("cron: disabled " + j.ID)
		}
	case "run":
		return m.cronRun(rest)
	case "fleet":
		m.cronFleet(rest)
	case "defaults", "job":
		m.cronPerms(fields, rest)
	case "exec":
		arg := strings.ToLower(strings.TrimSpace(rest))
		switch arg {
		case "", "status":
			if m.cfg.Cron.ExecEnabled() {
				m.sysChat("cron exec: ON — shell jobs and exec-opted-in jobs WILL run unattended")
			} else {
				m.sysChat("cron exec: OFF — shell/exec jobs are created but won't run (deny-by-default). Enable with /cron exec on")
			}
		case "on", "off":
			on := arg == "on"
			if err := m.cfg.Cron.SetExec(on); err != nil {
				m.sysChat("cron: " + err.Error())
			} else if on {
				m.sysChat("cron exec: ENABLED — shell + exec-opted-in jobs may now run UNATTENDED with dangerous tools, within /cron defaults and each job's own settings (Tenant's own config stays blocked). Disable with /cron exec off")
			} else {
				m.sysChat("cron exec: disabled — dangerous jobs are now inert (deny-by-default)")
			}
		default:
			m.sysChat("usage: /cron exec [on | off | status]")
		}
	default:
		m.sysChat("usage: /cron [list | add <schedule> | <prompt> | enable <id> | disable <id> | run <id> | rm <id> | exec on|off | fleet <id> <machine|group>...|none | defaults | job <id>]")
	}
	return nil
}

func (m *model) cronRun(id string) tea.Cmd {
	if id == "" {
		m.sysChat("usage: /cron run <id>")
		return nil
	}
	c := m.cfg.Cron
	return func() tea.Msg {
		if err := c.RunNow(id); err != nil {
			return sysChatMsg{text: "cron: " + err.Error()}
		}
		return sysChatMsg{text: "cron: running " + id + " now — result will appear in the feed"}
	}
}

func (m *model) cronFleet(rest string) {
	fc, ok := m.cfg.Cron.(CronFleetControl)
	ff := strings.Fields(rest)
	if !ok || len(ff) < 2 {
		m.sysChat("usage: /cron fleet <id> <machine|group>... | none   (the fleet machines and groups this job may reach; none by default)")
		return
	}
	names := ff[1:]
	if len(names) == 1 && strings.EqualFold(names[0], "none") {
		names = nil
	}
	j, err := fc.SetFleet(ff[0], names)
	switch {
	case err != nil:
		m.sysChat("cron: " + err.Error())
	case len(j.Fleet) == 0:
		m.sysChat("cron: " + j.ID + " reaches no fleet machine")
	default:
		m.sysChat("cron: " + j.ID + " may reach " + strings.Join(j.Fleet, ", ") + " and no other fleet machine; each call is still checked by that machine's scheme, and unattended, ask means no")
	}
}

type CronPermsControl interface {
	CronPerms(args []string) (string, error)
}

func (m *model) cronPerms(args []string, rest string) {
	if strings.EqualFold(args[0], "job") && m.cronEdit(rest) {
		return
	}
	pc, ok := m.cfg.Cron.(CronPermsControl)
	if !ok {
		m.sysChat("cron permissions are not available in this session")
		return
	}
	text, err := pc.CronPerms(args)
	if err != nil {
		text = "cron: " + err.Error()
	}
	m.sysChat(text)
}

type CronEditControl interface {
	CronEdit(id, field, text string) (string, error)
}

func cutWord(s string) (word, rest string) {
	s = strings.TrimSpace(s)
	if i := strings.IndexFunc(s, unicode.IsSpace); i >= 0 {
		return s[:i], strings.TrimSpace(s[i:])
	}
	return s, ""
}

func (m *model) cronEdit(rest string) bool {
	id, rest := cutWord(rest)
	field, text := cutWord(rest)
	switch field = strings.ToLower(field); field {
	case "prompt", "schedule", "tz", "name":
	default:
		return false
	}
	ec, ok := m.cfg.Cron.(CronEditControl)
	if !ok {
		return false
	}
	said, err := ec.CronEdit(id, field, text)
	if err != nil {
		said = "cron: " + err.Error()
	}
	m.sysChat(said)
	return true
}

func (m *model) renderCronList() (string, string) {
	jobs := m.cfg.Cron.Jobs()
	var p, s strings.Builder
	const title = "Cron jobs"
	execState := "exec: off (dangerous jobs inert)"
	execStyle := cDim
	if m.cfg.Cron.ExecEnabled() {
		execState = "exec: ON (shell/exec jobs run unattended)"
		execStyle = cErr
	}
	p.WriteString(title + "  [" + execState + "]\n")
	s.WriteString(cHeading.Render(title) + "  " + execStyle.Render("["+execState+"]") + "\n")
	if len(jobs) == 0 {
		const empty = "(no jobs) — recurring agent-prompt jobs run unattended, read/comms-safe."
		const hint = "Add one with /cron add <schedule> | <prompt>  (e.g. 0 9 * * 1-5 | run the tests)."
		p.WriteString("  " + empty + "\n  " + hint)
		s.WriteString("  " + cOffMark.Render(empty) + "\n  " + cDim.Render(hint))
		return p.String(), s.String()
	}
	for _, j := range jobs {
		name := j.Name
		if name == "" {
			name = j.ID
		}
		mark, markStyled := "○", cOffMark.Render("○")
		if j.Enabled {
			mark, markStyled = "●", cOnMark.Render("●")
		}
		mode := cronMode(j)
		head := fmt.Sprintf("%s %s  %s  [%s]  id:%s  next:%s", mark, name, j.Spec, mode, j.ID, cronDash(j.NextRun))
		p.WriteString("  " + head + "\n")
		modeStyle := cDim
		if j.Exec || j.Kind == "shell" {
			modeStyle = cErr
		}
		s.WriteString("  " + markStyled + " " + cName.Render(name) + "  " +
			cKey.Render(j.Spec) + "  " + modeStyle.Render("["+mode+"]") + " " +
			cDim.Render("id:"+j.ID+" next:"+cronDash(j.NextRun)) + "\n")

		prompt := "    " + cronClip(j.Prompt, 88)
		p.WriteString(prompt + "\n")
		s.WriteString("    " + cDim.Render(cronClip(j.Prompt, 88)) + "\n")
		cronStateLine(&p, &s, j)

		if j.LastStatus != "" {
			st := "    last: " + j.LastStatus + " @ " + cronDash(j.LastRun)
			p.WriteString(st + "\n")
			style := cDim
			switch j.LastStatus {
			case "ok":
				style = cOK
			case "error":
				style = cErr
			}
			s.WriteString("    " + style.Render("last: "+j.LastStatus+" @ "+cronDash(j.LastRun)) + "\n")
		}
	}
	hint := fmt.Sprintf("%d job(s) — /cron run <id> to run now, /cron disable <id> to pause.", len(jobs))
	p.WriteString("  " + hint)
	s.WriteString("  " + cDim.Render(hint))
	return p.String(), s.String()
}

func cronMode(j CronJobView) string {
	mode := cmp.Or(j.Kind, "prompt")
	if j.Exec {
		mode += "+exec"
	}
	if j.TZ != "" {
		mode += " " + j.TZ
	}
	if len(j.Fleet) > 0 {
		mode += " fleet:" + strings.Join(j.Fleet, ",")
	}
	if j.Machine != "" {
		mode += " on:" + j.Machine
	}
	if j.Held != "" {
		mode += " · " + j.Held
	}
	return mode
}

func cronStateLine(plain, styled *strings.Builder, j CronJobView) {
	if j.State == "" {
		return
	}
	line := j.State
	if j.Note != "" {
		line += ": " + j.Note
	}
	plain.WriteString("    " + line + "\n")
	styled.WriteString("    " + cDim.Render(line) + "\n")
}

func parseCronAdd(specPart string) (CronAddSpec, error) {
	var s CronAddSpec
	toks := strings.Fields(specPart)
	i := 0
	for ; i < len(toks); i++ {
		t := toks[i]
		switch {
		case strings.EqualFold(t, "shell"):
			s.Kind = "shell"
		case strings.EqualFold(t, "exec"):
			s.Exec = true
		case strings.HasPrefix(strings.ToLower(t), "tz="):
			s.TZ = t[len("tz="):]
		case strings.HasPrefix(strings.ToLower(t), "on="):
			s.Machine, s.Kind = t[len("on="):], "shell"
			if s.Machine == "" {
				return s, errors.New("on= names no machine")
			}
		default:
			s.Spec = strings.TrimSpace(strings.Join(toks[i:], " "))
			return s, nil
		}
	}
	return s, nil
}

func cronDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

func cronClip(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	if n < 1 {
		return ""
	}
	return string(r[:n-1]) + "…"
}

func slashDeliver(m *model, line string) tea.Cmd {
	_, _, arg := slashParts(line)
	d := m.cfg.Deliver
	if d == nil {
		m.sysChat("deliver not available in this session")
		return nil
	}
	if arg == "" {
		cur := d.Deliver()
		m.sysChat("deliver: " + cur + " (" + deliverWhere(cur) + ")  ·  choices: " + strings.Join(d.DeliverTargets(), ", "))
		return nil
	}
	target := strings.ToLower(arg)
	if err := d.SetDeliver(target); err != nil {
		m.sysChat("deliver: " + err.Error())
		return nil
	}
	m.sysChat("deliver: " + target + " — " + deliverWhere(target))
	return nil
}

func deliverWhere(target string) string {
	if target == "" || target == "feed" {
		return "cron and /goal results go to the activity feed only"
	}
	return "cron and /goal results also go to " + strings.ToUpper(target[:1]) + target[1:] + "; the feed always keeps them"
}

func cronCommands() []*slashCommand {
	return []*slashCommand{
		{Names: []string{"/cron", "/cronjob"}, Section: "automation", Run: slashCron,
			Summary: "recurring agent-prompt jobs: list, add, enable, run, remove, exec switch",
			Rows: []cmdreg.Row{
				{Syntax: "/cron [list]", Desc: "view scheduled recurring jobs"},
				{Syntax: "/cron add <sched> | <prompt>", Desc: "schedule a job, e.g. 0 9 * * 1-5 | run the tests"},
				{Syntax: "/cron add on=<machine> <sched> | <command>", Desc: "schedule a command on a fleet machine; each run is reported back here"},
				{Syntax: "/cron enable <id> | disable <id>", Desc: "pause or resume a job"},
				{Syntax: "/cron run <id>", Desc: "run a job once now (result appears in the feed)"},
				{Syntax: "/cron rm <id>", Desc: "delete a job"},
				{Syntax: "/cron exec on|off", Desc: "global kill-switch for dangerous shell/exec jobs (default off)"},
				{Syntax: "/cron fleet <id> <machine|group>... | none", Desc: "the fleet machines and groups a job may reach, as its own list (none by default)"},
				{Syntax: "/cron defaults", Desc: "what a job follows unless it has its own value, and what your agent may schedule"},
				{Syntax: "/cron defaults execute on|off | fleet <machine|group>...|none", Desc: "the default for execute, and for the fleet machines and groups a job may reach"},
				{Syntax: "/cron defaults set <category> allow|deny", Desc: "the default for one kind of action, e.g. /cron defaults set send deny"},
				{Syntax: "/cron defaults agent <host|host-exec|fleet|fleet-exec> allow|ask|deny", Desc: "what your agent may schedule: a job on this computer only, or one that runs on or reaches a fleet machine, with execute off or on"},
				{Syntax: "/cron job <id> prompt <text or command>", Desc: "change what one job does, e.g. /cron job j1 prompt check the build and tell me what failed"},
				{Syntax: "/cron job <id> schedule <sched> | tz <zone>|default | name <text>|none", Desc: "change when one job runs, its time zone or its name, one at a time, e.g. /cron job j1 schedule 0 9 * * 1-5"},
				{Syntax: "/cron job <id> starts inside|outside", Desc: "whether one job's commands start in the sandbox (the default) or outside it"},
				{Syntax: "/cron job <id> [execute … | fleet … | set <category> … | improve off|ask|allow | data internal|external | reset]", Desc: "one job's settings, each its own value or default; improve off keeps the job's instructions and skills as they are, ask suggests a change from its runs, allow applies it; data internal keeps its runs from a model outside; reset puts it back on the defaults"},
			}},
		{Names: []string{"/deliver"}, Section: "automation", Run: slashDeliver,
			Summary: "where cron and /goal results go besides the activity feed",
			Rows: []cmdreg.Row{
				{Syntax: "/deliver", Desc: "where cron and /goal results go besides the feed, and the choices"},
				{Syntax: "/deliver feed|discord|telegram", Desc: "send them to a channel too (it must be on with an operator set); feed = the feed only"},
			}},
	}
}
