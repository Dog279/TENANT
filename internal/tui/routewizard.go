package tui

import (
	"fmt"
	"strconv"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
)

type RouteConfigureInfo struct {
	Cloud               []ModelInfo
	Local               []ModelInfo
	BigRole             string
	Mode                string
	NeverCloud          bool
	MinComplexityForBig int
	StickySession       bool
}

type routeWizardMsg struct {
	text string
	next *listPicker
}

func (m *model) startRouteConfigure() tea.Cmd {
	ctl := m.cfg.Route
	if m.cfg.Models == nil {
		m.sysChat("model control unavailable — /route configure needs it to list and switch models")
		return nil
	}
	m.appendFeed(cDim.Render("⟳ loading route inventory…"))
	return func() tea.Msg {
		info, err := ctl.ConfigureInfo()
		if err != nil {
			return sysChatMsg{text: "route configure: " + safeErr(err)}
		}
		if len(info.Cloud) == 0 {
			return sysChatMsg{text: "no cloud providers configured — add one with `/model add-cloud <kind> <api-key>` (zai/openai/grok/anthropic/sakana), then re-run /route configure"}
		}
		intro := "Route configure — 3 steps: ① big cloud model → ② small local model → ③ policy. Picks apply immediately; esc skips ahead."
		if len(info.Cloud) == 1 {
			msg := m.routeBigModelStep(info, info.Cloud[0], false)
			if w, ok := msg.(routeWizardMsg); ok {
				w.text = strings.TrimSpace(intro + "\n" + w.text)
				return w
			}
			return msg
		}
		return routeWizardMsg{text: intro, next: m.routeBigProviderPicker(info)}
	}
}

func routeProviderLabels(infos []ModelInfo, markName string) (labels []string, byLabel map[string]ModelInfo, mark string) {
	byLabel = make(map[string]ModelInfo, len(infos))
	for _, info := range infos {
		label := info.Name + "  ·  " + info.Kind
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
		if markName != "" && mark == "" && info.Name == markName {
			mark = label
		}
	}
	return labels, byLabel, mark
}

func (m *model) routeBigProviderPicker(info RouteConfigureInfo) *listPicker {
	labels, byLabel, mark := routeProviderLabels(info.Cloud, info.BigRole)
	return &listPicker{
		title:       "① big (cloud) model — pick a provider",
		hint:        "↑/↓ select · enter fetch models · esc skip to small model",
		items:       labels,
		currentMark: mark,
		selected:    pickerIndexOf(labels, mark),
		onSelect: func(choice string) tea.Cmd {
			p := byLabel[choice]
			return func() tea.Msg { return m.routeBigModelStep(info, p, true) }
		},
		onCancel: func() tea.Cmd {
			return func() tea.Msg { return m.routeSmallStep(info, "big leg unchanged") }
		},
	}
}

func (m *model) routeBigModelStep(info RouteConfigureInfo, p ModelInfo, picked bool) tea.Msg {
	ctl := m.cfg.Route
	list, err := m.cfg.Models.ListProviderModels(p.Name)
	if err != nil || len(list) == 0 {
		note := p.Name + " reported no models"
		if err != nil {
			note = "could not fetch live models from " + p.Name + " (" + safeErr(err) + ")"
		}
		if !picked {
			return m.routeSmallStep(info, note+" — big leg unchanged (re-run /route configure when the endpoint is reachable)")
		}
		status, aerr := ctl.SetBig(p.Name, "")
		if aerr != nil {
			return m.routeSmallStep(info, "✗ set big leg: "+safeErr(aerr)+" — big leg unchanged")
		}
		return m.routeSmallStep(info, note+" — kept its saved model.\n"+status)
	}
	return routeWizardMsg{next: &listPicker{
		title:       fmt.Sprintf("① big (cloud) model — %s (%d available)", p.Name, len(list)),
		hint:        "↑/↓ select · enter set big model · esc skip to small model",
		items:       list,
		currentMark: p.Model,
		selected:    pickerIndexOf(list, p.Model),
		onSelect: func(choice string) tea.Cmd {
			return func() tea.Msg {
				status, err := ctl.SetBig(p.Name, choice)
				if err != nil {
					return m.routeSmallStep(info, "✗ set big leg: "+safeErr(err)+" — big leg unchanged")
				}
				return m.routeSmallStep(info, status)
			}
		},
		onCancel: func() tea.Cmd {
			return func() tea.Msg { return m.routeSmallStep(info, "big leg unchanged") }
		},
	}}
}

func (m *model) routeSmallStep(info RouteConfigureInfo, status string) tea.Msg {
	if len(info.Local) == 0 {
		return m.routePolicyStep(strings.TrimSpace(status + "\nno local providers configured — skipping the small-model step"))
	}
	if len(info.Local) == 1 {
		return m.routeSmallModelStep(info.Local[0], status, false)
	}
	active := ""
	for _, p := range info.Local {
		if p.Active {
			active = p.Name
			break
		}
	}
	labels, byLabel, mark := routeProviderLabels(info.Local, active)
	return routeWizardMsg{text: status, next: &listPicker{
		title:       "② small (local) model — pick a provider",
		hint:        "↑/↓ select · enter fetch models · esc skip to policy",
		items:       labels,
		currentMark: mark,
		selected:    pickerIndexOf(labels, mark),
		onSelect: func(choice string) tea.Cmd {
			p := byLabel[choice]
			return func() tea.Msg { return m.routeSmallModelStep(p, "", true) }
		},
		onCancel: func() tea.Cmd {
			return func() tea.Msg { return m.routePolicyStep("small leg unchanged") }
		},
	}}
}

func (m *model) routeSmallModelStep(p ModelInfo, status string, picked bool) tea.Msg {
	models := m.cfg.Models
	list, err := models.ListProviderModels(p.Name)
	if err != nil {
		return m.routePolicyStep(strings.TrimSpace(status +
			"\ncould not fetch models from " + p.Name + ": " + safeErr(err) +
			" — small leg unchanged (try `/model use " + p.Name + "` later)"))
	}
	if len(list) == 0 {
		if !picked {
			return m.routePolicyStep(strings.TrimSpace(status + "\n" + p.Name + " reported no models — small leg unchanged"))
		}
		s, _, uerr := models.UseModel(p.Name, "")
		if uerr != nil {
			return m.routePolicyStep(strings.TrimSpace(status + "\n" + p.Name + " reported no models, and switching failed: " + safeErr(uerr)))
		}
		return m.routePolicyStep(strings.TrimSpace(status + "\n" + p.Name + " reported no models — switched to its saved default:\n" + s))
	}
	return routeWizardMsg{text: status, next: &listPicker{
		title:       fmt.Sprintf("② small (local) model — %s (%d available)", p.Name, len(list)),
		hint:        "↑/↓ select · enter switch planner · esc skip to policy",
		items:       list,
		currentMark: p.Model,
		selected:    pickerIndexOf(list, p.Model),
		onSelect: func(choice string) tea.Cmd {
			return func() tea.Msg {
				s, _, uerr := models.UseModel(p.Name, choice)
				if uerr != nil {
					return m.routePolicyStep("✗ switch to " + choice + " failed: " + safeErr(uerr))
				}
				return m.routePolicyStep(s)
			}
		},
		onCancel: func() tea.Cmd {
			return func() tea.Msg { return m.routePolicyStep("small leg unchanged") }
		},
	}}
}

func (m *model) routePolicyStep(status string) tea.Msg {
	info, err := m.cfg.Route.ConfigureInfo()
	if err != nil {
		return sysChatMsg{text: strings.TrimSpace(status + "\nroute configure: " + safeErr(err))}
	}
	return routeWizardMsg{text: status, next: m.routePolicyMenu(info)}
}

const routePolicyDone = "✓ done — show status + test hints"

func (m *model) routePolicyMenu(info RouteConfigureInfo) *listPicker {
	offload := "local only (never_cloud)"
	if !info.NeverCloud {
		offload = "cloud allowed"
	}
	sticky := "off"
	if info.StickySession {
		sticky = "on"
	}
	rows := []string{
		"mode  ·  " + info.Mode,
		"cloud offload  ·  " + offload,
		"min complexity for big  ·  " + strconv.Itoa(info.MinComplexityForBig),
		"sticky session  ·  " + sticky,
		routePolicyDone,
	}
	return &listPicker{
		title: "③ policy — pick a knob to tune",
		hint:  "↑/↓ select · enter tune · esc finish",
		items: rows,
		onSelect: func(choice string) tea.Cmd {
			switch {
			case choice == routePolicyDone:
				return m.routeFinishCmd()
			case strings.HasPrefix(choice, "mode"):
				return startPickerCmd(m.routeModePicker(info))
			case strings.HasPrefix(choice, "cloud offload"):
				return startPickerCmd(m.routeOffloadPicker(info))
			case strings.HasPrefix(choice, "min complexity"):
				return startPickerCmd(m.routeComplexityPicker(info))
			case strings.HasPrefix(choice, "sticky session"):
				return startPickerCmd(m.routeStickyPicker(info))
			}
			return nil
		},
		onCancel: func() tea.Cmd { return m.routeFinishCmd() },
	}
}

func (m *model) routeApplyPolicyCmd(field, value string) tea.Cmd {
	ctl := m.cfg.Route
	return func() tea.Msg {
		var status string
		var err error
		if field == "mode" {
			status, err = ctl.SetMode(value)
		} else {
			status, err = ctl.SetPolicy(field, value)
		}
		if err != nil {
			return m.routePolicyStep("route: " + err.Error())
		}
		return m.routePolicyStep(status)
	}
}

func routeValueMark(items []string, word string) string {
	for _, it := range items {
		if f := strings.Fields(it); len(f) > 0 && f[0] == word {
			return it
		}
	}
	return ""
}

func (m *model) routeModePicker(info RouteConfigureInfo) *listPicker {
	items := []string{
		"off — routing disabled; the planner serves every turn",
		"shadow — classify + log only; model selection unchanged (safe)",
		"assisted — suggests the big model; accept a suggestion with !big",
		"on — routes TUI turns live; relays/cron stay shadow",
		"everywhere — routes all surfaces incl. relays (graduation gate must PASS)",
	}
	mark := routeValueMark(items, info.Mode)
	return &listPicker{
		title:       "mode — rollout ladder",
		hint:        "↑/↓ select · enter apply · esc back",
		items:       items,
		currentMark: mark,
		selected:    pickerIndexOf(items, mark),
		onSelect: func(choice string) tea.Cmd {
			return m.routeApplyPolicyCmd("mode", strings.Fields(choice)[0])
		},
		onCancel: func() tea.Cmd { return startPickerCmd(m.routePolicyMenu(info)) },
	}
}

func (m *model) routeOffloadPicker(info RouteConfigureInfo) *listPicker {
	allowed := fmt.Sprintf("allowed — complexity ≥ %d turns may route to the big cloud model", info.MinComplexityForBig)
	blocked := "blocked — big-tier selections clamp to the local model (never_cloud)"
	items := []string{allowed, blocked}
	mark := allowed
	if info.NeverCloud {
		mark = blocked
	}
	return &listPicker{
		title:       "cloud offload — may routed turns leave this machine?",
		hint:        "↑/↓ select · enter apply · esc back",
		items:       items,
		currentMark: mark,
		selected:    pickerIndexOf(items, mark),
		onSelect: func(choice string) tea.Cmd {
			return m.routeApplyPolicyCmd("never_cloud", strconv.FormatBool(strings.HasPrefix(choice, "blocked")))
		},
		onCancel: func() tea.Cmd { return startPickerCmd(m.routePolicyMenu(info)) },
	}
}

func (m *model) routeComplexityPicker(info RouteConfigureInfo) *listPicker {
	items := []string{
		"1 — nearly everything routes big (most aggressive)",
		"2 — only trivial prompts stay local",
		"3 — balanced",
		"4 — only hard prompts route big (default)",
		"5 — only the hardest prompts route big",
	}
	mark := routeValueMark(items, strconv.Itoa(info.MinComplexityForBig))
	return &listPicker{
		title:       "min complexity for big — classifier threshold (1–5)",
		hint:        "↑/↓ select · enter apply · esc back",
		items:       items,
		currentMark: mark,
		selected:    pickerIndexOf(items, mark),
		onSelect: func(choice string) tea.Cmd {
			return m.routeApplyPolicyCmd("min_complexity_for_big", strings.Fields(choice)[0])
		},
		onCancel: func() tea.Cmd { return startPickerCmd(m.routePolicyMenu(info)) },
	}
}

func (m *model) routeStickyPicker(info RouteConfigureInfo) *listPicker {
	items := []string{
		"on — a session that went big stays big until a budget-checked downswitch (default)",
		"off — re-decide the tier fresh every turn",
	}
	mark := items[1]
	if info.StickySession {
		mark = items[0]
	}
	return &listPicker{
		title:       "sticky session — keep the tier across turns?",
		hint:        "↑/↓ select · enter apply · esc back",
		items:       items,
		currentMark: mark,
		selected:    pickerIndexOf(items, mark),
		onSelect: func(choice string) tea.Cmd {
			return m.routeApplyPolicyCmd("sticky_session", strconv.FormatBool(strings.HasPrefix(choice, "on")))
		},
		onCancel: func() tea.Cmd { return startPickerCmd(m.routePolicyMenu(info)) },
	}
}

func (m *model) routeFinishCmd() tea.Cmd {
	ctl, ctx := m.cfg.Route, m.ctx
	return func() tea.Msg {
		var b strings.Builder
		b.WriteString("Route configure complete.\n\n")
		b.WriteString(ctl.Status(ctx))
		if info, err := ctl.ConfigureInfo(); err == nil {
			if info.Mode == "off" {
				b.WriteString("\n\nnote: routing is OFF — set mode to shadow to start collecting decisions, or on to route live.")
			} else if info.NeverCloud && (info.Mode == "on" || info.Mode == "everywhere") {
				b.WriteString("\n\nnote: cloud offload is 'local only' (never_cloud) — big-tier selections clamp to the local model until you allow cloud in the policy step.")
			}
		}
		b.WriteString("\n\ntest it: send a prompt, then `/route why` (latest decision) · `/route stats` (rates + graduation gate) · prefix !big or !local to override a turn")
		return sysChatMsg{text: b.String()}
	}
}
