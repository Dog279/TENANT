package tui

import (
	"fmt"
	"strconv"
	"strings"
	"tenant/internal/cmdreg"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
)

func slashJudge(m *model, line string) tea.Cmd {
	_, _, arg := slashParts(line)
	j := m.cfg.Judge
	if j == nil {
		m.sysChat("the judge isn't available in this session")
		return nil
	}
	f := strings.Fields(arg)
	sub := ""
	if len(f) > 0 {
		sub = strings.ToLower(f[0])
	}
	switch {
	case sub == "" || sub == "status":
		m.sysChat(j.Status())
	case sub == "on" || sub == "off":
		on := sub == "on"
		if on {
			m.sysChat("judge: asking the server first…")
		}
		return func() tea.Msg {
			status, err := j.Set(on)
			if err != nil {
				return sysChatMsg{text: "judge: " + err.Error()}
			}
			return sysChatMsg{text: "⚖ " + status}
		}
	case sub == "use":
		kind, modelID := "clef", ""
		if len(f) > 1 {
			kind = f[1]
		}
		if len(f) > 2 {
			modelID = f[2]
		}
		return m.judgeUseFlow(kind, modelID)
	case sub == "rounds" && len(f) == 2:
		n, err := strconv.Atoi(f[1])
		if err != nil {
			m.sysChat("usage: /judge rounds <1-5>")
			return nil
		}
		msg, err := j.Rounds(n)
		if err != nil {
			m.sysChat("judge: " + err.Error())
		} else {
			m.sysChat("⚖ " + msg)
		}
	default:
		m.sysChat("usage: /judge | /judge on|off | /judge use clef [model] | /judge rounds <1-5>")
	}
	return nil
}

func (m *model) judgeUseFlow(kind, modelID string) tea.Cmd {
	j := m.cfg.Judge
	saved, hasKey := j.Saved()
	m.setupEntry = &setupEntryState{label: "judge server", apply: func(addr string) tea.Cmd {
		addr = strings.TrimSpace(addr)
		if addr == "" {
			addr = saved
		}
		if addr == "" {
			m.sysChat("judge: no server address given — nothing changed")
			return nil
		}
		m.setupEntry = &setupEntryState{label: "judge key", masked: true, apply: func(key string) tea.Cmd {
			key = strings.TrimSpace(key)
			m.sysChat("judge: asking the server first…")
			return func() tea.Msg {
				status, err := j.Setup(kind, addr, key, modelID)
				if err != nil {
					return sysChatMsg{text: "judge: " + err.Error() + " — nothing saved"}
				}
				return sysChatMsg{text: "⚖ " + status}
			}
		}}
		m.input.EchoMode = textinput.EchoPassword
		hint := "now the server's key, then Enter (hidden; leave blank for none"
		if hasKey {
			hint += " — a key is saved, blank removes it"
		}
		m.sysChat(hint + " · /cancel to abort)")
		return nil
	}}
	hint := "enter the judge server's address (http://host:30000), then Enter"
	if saved != "" {
		hint += " · blank keeps " + saved
	}
	m.sysChat(hint + " · /cancel to abort")
	return nil
}

func slashModel(m *model, line string) tea.Cmd {
	_, _, arg := slashParts(line)
	if cmd := m.handleModel(arg); cmd != nil {
		return cmd
	}
	return nil
}

func slashEval(m *model, line string) tea.Cmd {
	_, _, arg := slashParts(line)
	m.handleEval(arg)
	return nil
}

func slashRoute(m *model, line string) tea.Cmd {
	_, _, arg := slashParts(line)
	return m.handleRoute(arg)
}

func slashCeiling(m *model, line string) tea.Cmd {
	_, _, arg := slashParts(line)
	if m.cfg.Models == nil {
		m.sysChat("loop-ceiling tuning is not available in this session")
		return nil
	}
	if strings.TrimSpace(arg) == "" {
		shown := "no limit"
		if n := m.cfg.Models.LoopCeiling(); n > 0 {
			shown = strconv.Itoa(n)
		}
		m.sysChat(fmt.Sprintf("loop ceiling = %s (max planner↔tool iterations per turn, per agent) — set with /ceiling <n>, remove with /ceiling off\n%s", shown, repeatGuardLine(m.cfg.Models.RepeatGuard())))
		return nil
	}
	if f := strings.Fields(arg); f[0] == "repeat" {
		return slashRepeatGuard(m, f[1:])
	}
	n, err := strconv.Atoi(strings.TrimSpace(arg))
	if strings.TrimSpace(arg) == "off" {
		n, err = 0, nil
	}
	if err != nil {
		m.sysChat("usage: /ceiling <number>   (e.g. /ceiling 30), or /ceiling off for no limit")
		return nil
	}
	status, err := m.cfg.Models.SetLoopCeiling(n)
	if err != nil {
		m.sysChat("error: " + err.Error())
		return nil
	}
	m.appendFeed(cOK.Render("⟳ " + status))
	m.sysChat(status)
	return nil
}

func slashRepeatGuard(m *model, args []string) tea.Cmd {
	if len(args) == 0 {
		m.sysChat(repeatGuardLine(m.cfg.Models.RepeatGuard()))
		return nil
	}
	var n int
	switch a := strings.ToLower(args[0]); a {
	case "off", "0":
		n = -1
	case "default":
		n = 0
	default:
		v, err := strconv.Atoi(a)
		if err != nil || v < 0 {
			m.sysChat("usage: /ceiling repeat <n|off|default>   (e.g. /ceiling repeat 12; 0 = off)")
			return nil
		}
		n = v
	}
	status, err := m.cfg.Models.SetRepeatGuard(n)
	if err != nil {
		m.sysChat("error: " + err.Error())
		return nil
	}
	m.appendFeed(cOK.Render("⟳ " + status))
	m.sysChat(status)
	return nil
}

func repeatGuardLine(n int) string {
	if n <= 0 {
		return "repeat guard = off — set with /ceiling repeat <n>"
	}
	return fmt.Sprintf("repeat guard = %d (the same tool calls getting the same results this many rounds in a row end the turn) — set with /ceiling repeat <n|off>", n)
}

func slashReasoning(m *model, line string) tea.Cmd {
	_, _, arg := slashParts(line)
	if m.cfg.Models == nil {
		m.sysChat("reasoning-effort tuning is not available in this session")
		return nil
	}
	if cmd := m.handleReasoning(strings.TrimSpace(arg)); cmd != nil {
		return cmd
	}
	return nil
}

func (m *model) handleEval(arg string) {
	if f := strings.Fields(arg); len(f) > 0 && f[0] == "model" {
		m.handleQualityModel(f[1:])
		return
	}
	if m.cfg.Eval == nil {
		m.sysChat("eval schedule not available in this session")
		return
	}
	say := func(msg string, err error) {
		if err != nil {
			m.sysChat("eval: " + err.Error())
			return
		}
		m.sysChat(msg)
	}
	f := strings.Fields(arg)
	switch {
	case len(f) == 0:
		m.sysChat(m.cfg.Eval.Status())
	case f[0] == "every" && len(f) == 2:
		say(m.cfg.Eval.SetEvery(f[1]))
	case f[0] == "at" && len(f) == 2:
		say(m.cfg.Eval.SetAt(f[1]))
	case f[0] == "off" && len(f) == 1:
		say(m.cfg.Eval.Off())
	case f[0] == "now" && len(f) == 1:
		say(m.cfg.Eval.RunNow())
	case f[0] == "trend":
		n := 10
		if len(f) == 2 {
			if v, err := strconv.Atoi(f[1]); err == nil && v > 0 {
				n = v
			}
		}
		m.sysChat(m.cfg.Eval.Trend(n))
	case f[0] == "diff" && len(f) == 1:
		say(m.cfg.Eval.Diff())
	default:
		m.sysChat("usage: /eval | /eval every <dur> | /eval at <HH:MM> | /eval off | /eval now | /eval trend [n] | /eval diff | /eval model [set <kind> <model> [endpoint]|clear]")
	}
}

func (m *model) handleQualityModel(f []string) {
	q := m.cfg.Quality
	if q == nil {
		m.sysChat("the Quality model isn't available in this session")
		return
	}
	sub := ""
	if len(f) > 0 {
		sub = strings.ToLower(f[0])
	}
	switch {
	case sub == "" || sub == "status":
		m.sysChat(q.Current())
	case sub == "clear" || sub == "default" || sub == "reset":
		if err := q.Clear(); err != nil {
			m.sysChat("Quality model: " + err.Error())
		} else {
			m.sysChat("Quality model: the main model grades its own answers again.")
		}
	case sub == "set":
		if len(f) < 3 {
			m.sysChat("usage: /eval model set <kind> <model> [endpoint]   (e.g. /eval model set anthropic claude-opus-4-8)")
			return
		}
		endpoint := ""
		if len(f) >= 4 {
			endpoint = f[3]
		}
		msg, err := q.Set(f[1], f[2], endpoint)
		if err != nil {
			m.sysChat("Quality model: " + err.Error())
		} else {
			m.sysChat("🔬 " + msg)
		}
	default:
		m.sysChat("usage: /eval model [status | set <kind> <model> [endpoint] | clear]")
	}
}

func (m *model) handleRoute(arg string) tea.Cmd {
	if m.cfg.Route == nil {
		m.sysChat("prompt routing not available in this session")
		return nil
	}
	f := strings.Fields(arg)
	sub := ""
	if len(f) > 0 {
		sub = strings.ToLower(f[0])
	}
	switch {
	case len(f) == 0 || (sub == "status" && len(f) == 1):
		ctl, ctx := m.cfg.Route, m.ctx
		return func() tea.Msg {
			return sysChatMsg{text: ctl.Status(ctx)}
		}
	case sub == "stats" && len(f) == 1:
		ctl := m.cfg.Route
		return func() tea.Msg { return sysChatMsg{text: ctl.Stats()} }
	case sub == "configure" && len(f) == 1:
		return m.startRouteConfigure()
	case (sub == "on" || sub == "off" || sub == "shadow" || sub == "assisted" || sub == "everywhere") && len(f) == 1:
		status, err := m.cfg.Route.SetMode(sub)
		if err != nil {
			m.sysChat("route: " + err.Error())
		} else {
			m.sysChat(status)
		}
		return nil
	case sub == "force" && len(f) == 2:
		status, err := m.cfg.Route.Force(f[1])
		if err != nil {
			m.sysChat("route: " + err.Error())
		} else {
			m.sysChat(status)
		}
		return nil
	case sub == "why" && len(f) <= 2:
		n := 1
		if len(f) == 2 {
			v, err := strconv.Atoi(f[1])
			if err != nil || v <= 0 {
				m.sysChat("usage: /route <status|configure|on|off|shadow|assisted|everywhere|stats|force <profileID>|why [n]>")
				return nil
			}
			n = v
		}
		m.sysChat(m.cfg.Route.Why(n))
		return nil
	default:
		m.sysChat("usage: /route <status|configure|on|off|shadow|assisted|everywhere|stats|force <profileID>|why [n]>")
		return nil
	}
}

func (m *model) handleModel(arg string) (cmd tea.Cmd) {
	if m.cfg.Models == nil {
		m.sysChat("model switching is not available in this session")
		return
	}
	f := strings.Fields(arg)
	if len(f) == 0 {
		m.sysChatStyled(m.renderModelList())
		return
	}
	switch strings.ToLower(f[0]) {
	case "vision":
		if len(f) == 1 {
			m.sysChat(m.cfg.Models.Vision() + "\n(set with /model vision on|off|auto; auto lets Tenant probe the model)")
			return
		}
		status, err := m.cfg.Models.SetVision(f[1])
		if err != nil {
			m.sysChat("model: " + err.Error())
			return
		}
		m.appendFeed(cOK.Render("⟳ " + status))
		m.sysChat(status)
		return
	case "reload", "refresh":
		m.appendFeed(cDim.Render("⟳ reloading active provider key…"))
		status, err := m.cfg.Models.ReloadKeys()
		if err != nil {
			m.sysChat("model: reload failed: " + err.Error())
		} else if status == "" {
			m.sysChat("model: no active provider to reload")
		} else {
			m.sysChat(status)
		}
		return
	case "fallback":
		if len(f) == 1 {
			chain := m.cfg.Models.Fallback()
			if len(chain) == 0 {
				m.sysChat("no model fallback configured. Set one with `/model fallback <provider...>` so a rate-limited/unavailable model auto-routes to the next.")
			} else {
				m.sysChat("model fallback: " + strings.Join(chain, " → ") + "  (tried after the active model on 429 / out-of-credits / unreachable)\n" +
					"health gating: " + m.cfg.Models.HealthGating())
			}
			return
		}
		names := f[1:]
		if len(names) == 1 && strings.EqualFold(names[0], "off") {
			names = nil
		}
		status, err := m.cfg.Models.SetFallback(names)
		if err != nil {
			m.sysChat("model: fallback failed: " + err.Error())
		} else {
			m.sysChat("✓ " + status)
		}
		return
	case "use", "switch":
		if len(f) < 2 {
			cmd = m.startModelPicker()
			return
		}
		modelOverride := ""
		if len(f) >= 3 {
			modelOverride = f[2]
		}
		feedMsg := "⇄ switching model → " + f[1]
		if modelOverride != "" {
			feedMsg += " (" + modelOverride + ")"
		}
		feedMsg += "…"
		m.appendFeed(cDim.Render(feedMsg))
		status, active, err := m.cfg.Models.UseModel(f[1], modelOverride)
		if err != nil {
			m.appendFeed(cErr.Render("✗ model switch failed: " + clip(err.Error(), 70)))
			m.sysChat("could not switch: " + err.Error())
			return
		}
		if active != "" {
			m.cfg.Model = active
		}
		feedStyle := cOK
		if !strings.HasPrefix(status, "✓") {
			feedStyle = cErr
		}
		m.appendFeed(feedStyle.Render(status))
		m.sysChat(status)
		if strings.Contains(status, "UNREACHABLE") && m.cfg.Reconnect != nil {
			m.cfg.Reconnect.OnGenerationDown()
		}
	case "add":
		if len(f) == 2 {
			status, err := m.cfg.Models.AddModel(f[1], "", "")
			if err != nil {
				m.appendFeed(cErr.Render("✗ add backend failed: " + clip(err.Error(), 70)))
				m.sysChat("could not add backend: " + err.Error())
				return
			}
			m.appendFeed(cOK.Render("＋ backend added: " + f[1]))
			m.sysChat(status)
			return
		}
		if len(f) < 3 {
			m.sysChat("usage: /model add <name> <endpoint> [tool-format]   e.g. /model add gpu http://localhost:8000 qwen   |   keyless kinds: /model add claudecode")
			return
		}
		name, endpoint := f[1], f[2]
		doAdd := func(toolFmt string) {
			status, err := m.cfg.Models.AddModel(name, endpoint, toolFmt)
			if err != nil {
				m.appendFeed(cErr.Render("✗ add backend failed: " + clip(err.Error(), 70)))
				m.sysChat("could not add backend: " + err.Error())
				return
			}
			m.appendFeed(cOK.Render("＋ backend added: " + name + " (" + toolFmt + ")"))
			m.sysChat(status)
		}
		if len(f) >= 4 {
			doAdd(f[3])
			return
		}
		cmd = startPickerCmd(&listPicker{
			title:    "Tool format for " + name + " — how the model emits tool calls",
			hint:     "↑/↓ select · enter add · esc cancel  (match your model family; qwen for Qwen, etc.)",
			items:    modelToolFormats,
			selected: pickerIndexOf(modelToolFormats, defaultToolFormat),
			onSelect: func(choice string) tea.Cmd {
				return func() tea.Msg {
					doAdd(choice)
					return nil
				}
			},
			onCancel: func() tea.Cmd {
				return func() tea.Msg {
					return sysChatMsg{text: "model add cancelled — pick a tool format, or pass it explicitly: /model add " + name + " " + endpoint + " <qwen|gemma|llama|mistral|glm|openai>"}
				}
			},
		})
		return
	case "add-cloud", "addcloud":
		if len(f) < 3 {
			m.sysChat("usage: /model add-cloud <kind> <api-key>   e.g. /model add-cloud zai sk-xxxx   (kinds: zai, openai, grok, anthropic)")
			return
		}
		kind, key := f[1], f[2]
		status, err := m.cfg.Models.AddCloudModel(kind, key)
		if err != nil {
			m.appendFeed(cErr.Render("✗ add-cloud failed: " + clip(err.Error(), 70)))
			m.sysChat("could not add cloud backend: " + err.Error())
			return
		}
		m.appendFeed(cOK.Render("＋ cloud backend added: " + kind))
		m.sysChat(status)
		ctl := m.cfg.Models
		providerName := kind
		cmd = func() tea.Msg {
			models, err := ctl.ListProviderModels(providerName)
			if err != nil || len(models) == 0 {
				return sysChatMsg{
					text: "added but could not list model variants for picker: " + safeErr(err) +
						"\n(use `/model models " + providerName + "` later to see options)",
				}
			}
			return pickerStartMsg{picker: &listPicker{
				title: "Pick a model variant for " + providerName + " (" + fmt.Sprintf("%d available", len(models)) + ")",
				hint:  "↑/↓ select · enter pin & switch · esc keep catalog default",
				items: models,
				onSelect: func(choice string) tea.Cmd {
					return func() tea.Msg {
						s, _, perr := ctl.UseModel(providerName, choice)
						if perr != nil {
							return sysChatMsg{text: "pinned model but switch failed: " + perr.Error()}
						}
						return sysChatMsg{text: "✓ pinned " + choice + " on " + providerName + ":\n" + s}
					}
				},
				onCancel: func() tea.Cmd {
					return func() tea.Msg {
						return sysChatMsg{text: "kept catalog default for " + providerName + " (change later with `/model use " + providerName + " <model>`)"}
					}
				},
			}}
		}
	case "remove", "rm", "delete":
		if len(f) < 2 {
			m.sysChat("usage: /model remove <name>")
			return
		}
		status, err := m.cfg.Models.RemoveModel(f[1])
		if err != nil {
			m.sysChat("could not remove: " + err.Error())
			return
		}
		m.appendFeed(cSys.Render("－ backend removed: " + f[1]))
		m.sysChat(status)
	case "models", "model-list", "list-models":
		target := ""
		if len(f) >= 2 {
			target = f[1]
		}
		ids, err := m.cfg.Models.ListProviderModels(target)
		if err != nil {
			m.sysChat("could not list models: " + err.Error())
			return
		}
		if len(ids) == 0 {
			m.sysChat("(no models reported by the endpoint)")
			return
		}
		name := target
		if name == "" {
			name = "active"
		}
		var b strings.Builder
		fmt.Fprintf(&b, "models served by %q (%d):\n", name, len(ids))
		for _, id := range ids {
			fmt.Fprintf(&b, "  · %s\n", id)
		}
		b.WriteString("\nswitch + pin a variant with: /model use " + name + " <model>")
		m.sysChat(strings.TrimRight(b.String(), "\n"))
	case "pick", "picker", "choose":
		cmd = m.startModelPicker()
		return
	default:
		m.sysChat("usage: /model   |   /model pick   |   /model use <name> [<model>]   |   /model models [<name>]   |   /model add <name> <endpoint> [fmt]   |   /model add-cloud <kind> <api-key>   |   /model remove <name>")
	}
	return cmd
}

func (m *model) renderModelList() (string, string) {
	models := m.cfg.Models.ModelList()
	if len(models) == 0 {
		return "no model backends configured — `/model add <name> <endpoint>` or run `tenant setup`", ""
	}
	var p, s strings.Builder
	p.WriteString("Model backends  ● active  ○ idle   ·   /model use <name>\n")
	s.WriteString(feedTitleStyle.Render("Model backends") + cDim.Render("   ● active  ○ idle   ·   /model use <name>") + "\n")
	for _, mi := range models {
		mark, marker := "○", cDim.Render("○")
		if mi.Active {
			mark, marker = "●", cOK.Render("●")
		}
		model := mi.Model
		if model == "" {
			model = "(auto)"
		}
		degr := ""
		if mi.Degraded {
			degr = "  (degraded — echo fallback; /model use to recover)"
		}
		line := fmt.Sprintf("  %s %-14s %-10s %s  %s%s", mark, mi.Name, mi.Kind, model, mi.Endpoint, degr)
		p.WriteString(line + "\n")
		styled := fmt.Sprintf("  %s %s %s %s  %s%s", marker,
			cUser.Render(fmt.Sprintf("%-14s", mi.Name)), fmt.Sprintf("%-10s", mi.Kind),
			model, cDim.Render(mi.Endpoint), cErr.Render(degr))
		s.WriteString(styled + "\n")
	}
	if jl := m.cfg.Judge; jl != nil {
		if on, jm := jl.On(); on {
			p.WriteString("  ⚖ judge " + jm + " checks the active model's task answers  ·  /judge off\n")
			s.WriteString("  " + cOK.Render("⚖") + " judge " + cUser.Render(jm) + cDim.Render(" checks the active model's task answers  ·  /judge off") + "\n")
		}
	}
	return strings.TrimRight(p.String(), "\n"), strings.TrimRight(s.String(), "\n")
}

func (m *model) handleReasoning(arg string) tea.Cmd {
	ctl := m.cfg.Models
	if !ctl.ReasoningSupported() {
		m.sysChat("the active provider doesn't support reasoning effort — Sakana Fugu, a provider of kind vllm, and claudecode do.\nswitch with /model pick, then /reasoning.")
		return nil
	}
	if arg != "" {
		status, err := ctl.SetReasoningEffort(arg)
		if err != nil {
			m.sysChat("error: " + err.Error())
			return nil
		}
		m.appendFeed(cOK.Render("⟳ " + status))
		m.sysChat(status)
		return nil
	}
	items := []string{"default"}
	items = append(items, ctl.ReasoningLevels()...)
	valueOf := func(label string) string {
		if label == "default" {
			return "off"
		}
		return label
	}
	mark := "default"
	if cur := ctl.ReasoningEffort(); cur != "" {
		for _, it := range items {
			if it == cur {
				mark = it
				break
			}
		}
	}
	return startPickerCmd(&listPicker{
		title:       "Reasoning effort — current: " + reasoningLabel(ctl.ReasoningEffort()),
		hint:        "↑/↓ select · enter apply live · esc cancel",
		items:       items,
		currentMark: mark,
		selected:    pickerIndexOf(items, mark),
		onSelect: func(choice string) tea.Cmd {
			return func() tea.Msg {
				status, err := ctl.SetReasoningEffort(valueOf(choice))
				if err != nil {
					return sysChatMsg{text: "✗ " + err.Error()}
				}
				return sysChatMsg{text: status}
			}
		},
		onCancel: func() tea.Cmd {
			return func() tea.Msg { return sysChatMsg{text: "reasoning effort unchanged"} }
		},
	})
}

func reasoningLabel(effort string) string {
	if strings.TrimSpace(effort) == "" {
		return "default"
	}
	return effort
}

func (m *model) startModelPicker() tea.Cmd {
	infos := m.cfg.Models.ModelList()
	if len(infos) == 0 {
		m.sysChat("no model providers configured — add one with `/model add-cloud <kind> <api-key>` (zai/openai/grok/anthropic) or `/setup`")
		return nil
	}
	ctl := m.cfg.Models

	fetchAndPick := func(providerName, currentModel string) tea.Cmd {
		m.appendFeed(cDim.Render("⟳ fetching models from " + providerName + "…"))
		return func() tea.Msg {
			models, err := ctl.ListProviderModels(providerName)
			if err != nil {
				return sysChatMsg{text: "could not fetch models from " + providerName + ": " + safeErr(err) +
					"\n(try `/model use " + providerName + "` to switch without picking, or `/configure " + providerName + "` to set the key)"}
			}
			if len(models) == 0 {
				s, _, uerr := ctl.UseModel(providerName, "")
				if uerr != nil {
					return sysChatMsg{text: providerName + " reported no models, and switching failed: " + uerr.Error()}
				}
				return sysChatMsg{text: providerName + " reported no models — switched to its saved default:\n" + s}
			}
			return pickerStartMsg{picker: &listPicker{
				title:       "Pick a model for " + providerName + " (" + fmt.Sprintf("%d available", len(models)) + ")",
				hint:        "↑/↓ select · enter swap live · esc cancel",
				items:       models,
				currentMark: currentModel,
				selected:    pickerIndexOf(models, currentModel),
				onSelect: func(choice string) tea.Cmd {
					return func() tea.Msg {
						s, _, perr := ctl.UseModel(providerName, choice)
						if perr != nil {
							return sysChatMsg{text: "✗ switch to " + choice + " failed: " + perr.Error()}
						}
						return sysChatMsg{text: s}
					}
				},
				onCancel: func() tea.Cmd {
					return func() tea.Msg { return sysChatMsg{text: "kept current model for " + providerName} }
				},
			}}
		}
	}

	if len(infos) == 1 {
		return fetchAndPick(infos[0].Name, infos[0].Model)
	}

	labels := make([]string, 0, len(infos))
	byLabel := make(map[string]ModelInfo, len(infos))
	activeLabel := ""
	for _, info := range infos {
		label := info.Name
		if info.Model != "" {
			label += "  ·  " + info.Model
		}
		base := label
		for n := 2; ; n++ {
			if _, dup := byLabel[label]; !dup {
				break
			}
			label = fmt.Sprintf("%s (%d)", base, n)
		}
		labels = append(labels, label)
		byLabel[label] = info
		if info.Active {
			activeLabel = label
		}
	}
	return startPickerCmd(&listPicker{
		title:       "Switch model — pick a provider",
		hint:        "↑/↓ select · enter fetch models · esc cancel",
		items:       labels,
		currentMark: activeLabel,
		selected:    pickerIndexOf(labels, activeLabel),
		onSelect: func(choice string) tea.Cmd {
			info := byLabel[choice]
			return fetchAndPick(info.Name, info.Model)
		},
		onCancel: func() tea.Cmd {
			return func() tea.Msg { return sysChatMsg{text: "model switch cancelled"} }
		},
	})
}

var modelToolFormats = []string{"qwen", "gemma", "llama", "mistral", "glm", "openai"}

const defaultToolFormat = "gemma"

func modelCommands() []*slashCommand {
	return []*slashCommand{
		{Names: []string{"/model", "/models"}, Section: "model", Run: slashModel,
			Summary: "list, switch, add and remove model backends",
			Task:    "see or switch the model you are talking to",
			Rows: []cmdreg.Row{
				{Syntax: "/model", Desc: "list configured model backends + the active one"},
				{Syntax: "/model fallback <name...>", Desc: "auto-route to these providers when the active one 429s/out-of-credits/unreachable (off to clear)"},
				{Syntax: "/model pick", Desc: "arrow-key picker: pick a provider → its live cloud models → swap (or bare /model use)"},
				{Syntax: "/model use <name> [<model>]", Desc: "switch primary; optional model variant (e.g. /model use zai glm-5.1)"},
				{Syntax: "/model models [<name>]", Desc: "list model variants served by the provider's endpoint (live)"},
				{Syntax: "/model add-cloud <kind> <key>", Desc: "register a keyed cloud provider (zai/openai/grok/anthropic)"},
				{Syntax: "/model add claudecode", Desc: "register the Claude Code subscription backend (claude -p; no key)"},
				{Syntax: "/model add <name> <endpoint> [fmt]", Desc: "register a self-hosted vLLM backend mid-session"},
				{Syntax: "/model remove <name>", Desc: "delete a configured backend (not the active one)"},
				{Syntax: "/model reload", Desc: "re-resolve the active provider's key live (after a rotation)"},
				{Syntax: "/model vision [on|off|auto]", Desc: "whether the active model is sent images (auto = probe it)"},
			}},
		{Names: []string{"/ceiling", "/loops", "/loop-ceiling"}, Section: "model", Run: slashCeiling,
			Summary: "view or live-tune the loop ceiling (max tool calls per turn)",
			Rows: []cmdreg.Row{{Syntax: "/ceiling [n]", Desc: "view / live-tune the loop ceiling (max tool calls per turn)"},
				{Syntax: "/ceiling repeat [n|off]", Desc: "view / live-tune the repeat guard (identical rounds before a forced answer)"}}},
		{Names: []string{"/reasoning", "/effort"}, Section: "model", Run: slashReasoning,
			Summary: "pick or live-tune reasoning effort",
			Rows:    []cmdreg.Row{{Syntax: "/reasoning [level]", Desc: "arrow-key picker / live-tune reasoning effort (Fugu: high/xhigh · vLLM: none→max · claudecode: low→max)"}}},
		{Names: []string{"/route"}, Section: "model", Run: slashRoute,
			Summary: "prompt-router status, rollout stages, stats and explanations",
			Rows: []cmdreg.Row{
				{Syntax: "/route", Desc: "show prompt-router status + run a parseable classifier health probe"},
				{Syntax: "/route configure", Desc: "arrow-key wizard: big cloud model → small local model → policy"},
				{Syntax: "/route on|off|shadow|assisted|everywhere", Desc: "persist one explicit rollout stage"},
				{Syntax: "/route force <profileID>", Desc: "force an explicitly named profile (privacy override; logged)"},
				{Syntax: "/route stats", Desc: "show big/disagreement/failure rates, latency, and breaker trips"},
				{Syntax: "/route why [n]", Desc: "explain the nth most recent routing decision (default: latest)"},
			}},
		{Names: []string{"/eval"}, Section: "eval", Run: slashEval,
			Summary: "the nightly eval: schedule, run now, trend, per-task diff",
			Rows: []cmdreg.Row{
				{Syntax: "/eval", Desc: "show the nightly-eval schedule + last recorded run"},
				{Syntax: "/eval every <dur> | at <HH:MM> | off", Desc: "re-tune the schedule live (persists; one run per period, relaunch-proof)"},
				{Syntax: "/eval now", Desc: "queue one eval run on the improve scheduler (fires within a minute)"},
				{Syntax: "/eval trend [n]", Desc: "recent eval scores + regression verdicts (trend.jsonl)"},
				{Syntax: "/eval diff", Desc: "per-task movers vs the baseline — what improved, what declined and why"},
				{Syntax: "/eval model [set <kind> <model> [endpoint]|clear]", Desc: "the Quality model: which model grades eval answers (default: the main model grades its own); applies to tenant eval + the nightly check"},
			}},
		{Names: []string{"/judge"}, Section: "model", Run: slashJudge,
			Summary: "the Judge: a decision model that checks task answers and sends unfinished work back",
			Rows: []cmdreg.Row{
				{Syntax: "/judge", Desc: "the Judge's status: kind, model, server, key, on or off, rounds"},
				{Syntax: "/judge on|off", Desc: "switch the Judge (on asks the server one question first)"},
				{Syntax: "/judge use clef [model]", Desc: "set it up: prompts for the server's address, then its key (hidden; blank for none), asks the server once, saves, switches on"},
				{Syntax: "/judge rounds <1-5>", Desc: "how many times an answer may be sent back (default 3)"},
			}},
	}
}
