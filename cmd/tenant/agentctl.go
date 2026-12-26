package main

import (
	"context"
	"fmt"
	"strings"
	"sync"

	"tenant/internal/orchestra"
	"tenant/internal/tui"
)

type agentControl struct {
	mu     sync.Mutex
	cfgDir string
	rt     *TeamRuntime
}

func (ac *agentControl) limitRows() ([]orchestra.LimitRow, error) {
	read := budgetsOnDisk(ac.cfgDir)
	if ac.rt != nil && ac.rt.budgetsOnDisk != nil {
		read = ac.rt.budgetsOnDisk
	}
	b, err := read()
	if err != nil {
		return nil, err
	}
	return b.LimitRows(), nil
}

func (ac *agentControl) Limits() ([]tui.LimitRow, error) {
	rows, err := ac.limitRows()
	out := make([]tui.LimitRow, len(rows))
	for i, r := range rows {
		out[i] = tui.LimitRow{Name: r.Name, Key: r.Key, Value: r.Value, Note: r.Note}
	}
	return out, err
}

func (ac *agentControl) List() ([]tui.AgentInfo, error) {
	ac.mu.Lock()
	defer ac.mu.Unlock()
	lc, err := loadLaunchConfig(ac.cfgDir)
	if err != nil {
		return nil, err
	}
	agents := effectiveAgents(lc)
	out := make([]tui.AgentInfo, 0, len(agents))
	for _, name := range sortedAgentNames(agents) {
		ap := agents[name]
		pc := lc.Providers[ap.Provider]
		modelLabel := ap.Model
		switch {
		case modelLabel != "":
		case pc != nil && pc.Model != "":
			modelLabel = pc.Model
		case pc != nil:
			if pk, ok := providerKinds[pc.Kind]; ok {
				modelLabel = pk.DefaultModel
			}
		}
		if ap.Provider == "" {
			modelLabel = "(your model)"
		}
		out = append(out, tui.AgentInfo{
			Name:        name,
			Provider:    ap.Provider,
			Model:       modelLabel,
			Description: ap.Description,
			HasSoul:     strings.TrimSpace(ap.Soul) != "",
			Builtin:     ap.Builtin,
			Valid:       ap.Provider == "" || (pc != nil && modelLabel != ""),
		})
	}
	return out, nil
}

func (ac *agentControl) Add(name, provider, modelID, description, soul string) (string, error) {
	ac.mu.Lock()
	defer ac.mu.Unlock()
	name = strings.TrimSpace(name)
	provider = strings.TrimSpace(provider)
	if name == "" || provider == "" {
		return "", fmt.Errorf("name and provider are required")
	}
	if !safeAgentName(name) {
		return "", fmt.Errorf("agent name %q has unsafe characters (alphanumerics, dashes, underscores only)", name)
	}
	lc, err := loadLaunchConfig(ac.cfgDir)
	if err != nil {
		return "", err
	}
	pc := lc.Providers[provider]
	if pc == nil {
		return "", fmt.Errorf("provider %q is not configured (see /model or `tenant model list`)", provider)
	}
	mdl := strings.TrimSpace(modelID)
	if mdl == "" {
		mdl = pc.Model
	}
	if mdl == "" {
		if pk, ok := providerKinds[pc.Kind]; ok {
			mdl = pk.DefaultModel
		}
	}
	if mdl == "" {
		return "", fmt.Errorf("provider %q has no Model and the profile didn't set one — pass a model explicitly", provider)
	}
	if lc.Agents == nil {
		lc.Agents = map[string]*agentProfile{}
	}
	prior := lc.Agents[name]
	if prior != nil {
		if description == "" {
			description = prior.Description
		}
		if soul == "" {
			soul = prior.Soul
		}
	}
	lc.Agents[name] = &agentProfile{
		Provider:    provider,
		Model:       strings.TrimSpace(modelID),
		Description: strings.TrimSpace(description),
		Soul:        strings.TrimSpace(soul),
	}
	if err := lc.Save(ac.cfgDir); err != nil {
		return "", err
	}
	ac.publishRuntime(lc.Agents)
	return fmt.Sprintf("agent %q → %s/%s (effective)", name, provider, mdl), nil
}

func (ac *agentControl) Rename(oldName, newName string) (string, error) {
	ac.mu.Lock()
	defer ac.mu.Unlock()
	oldName = strings.TrimSpace(oldName)
	newName = strings.TrimSpace(newName)
	if oldName == "" || newName == "" {
		return "", fmt.Errorf("both old and new names are required")
	}
	if oldName == newName {
		return "", fmt.Errorf("old and new names are the same")
	}
	if !safeAgentName(newName) {
		return "", fmt.Errorf("new name %q has unsafe characters (alphanumerics, dashes, underscores only)", newName)
	}
	lc, err := loadLaunchConfig(ac.cfgDir)
	if err != nil {
		return "", err
	}
	ap := lc.Agents[oldName]
	if ap == nil {
		return "", fmt.Errorf("no agent named %q", oldName)
	}
	if _, taken := lc.Agents[newName]; taken {
		return "", fmt.Errorf("an agent named %q already exists — remove it first or pick a different name", newName)
	}
	delete(lc.Agents, oldName)
	lc.Agents[newName] = ap
	if err := lc.Save(ac.cfgDir); err != nil {
		return "", err
	}
	ac.publishRuntime(lc.Agents)
	return fmt.Sprintf("renamed %q → %q (identity + model + soul preserved)", oldName, newName), nil
}

func resolveAgentForEdit(lc *launchConfig, name string) (*agentProfile, string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return nil, "", fmt.Errorf("agent name is required")
	}
	if ap := lc.Agents[name]; ap != nil {
		return ap, name, nil
	}
	for n, ap := range lc.Agents {
		if strings.EqualFold(n, name) {
			return ap, n, nil
		}
	}
	for n, bi := range builtinAgentProfiles() {
		if strings.EqualFold(n, name) {
			cp := *bi
			cp.Builtin = false
			if lc.Agents == nil {
				lc.Agents = map[string]*agentProfile{}
			}
			lc.Agents[n] = &cp
			return lc.Agents[n], n, nil
		}
	}
	return nil, "", fmt.Errorf("no agent named %q (see /agents)", name)
}

func (ac *agentControl) SetModel(name, provider, modelID string) (string, error) {
	ac.mu.Lock()
	defer ac.mu.Unlock()
	name = strings.TrimSpace(name)
	provider = strings.TrimSpace(provider)
	if name == "" || provider == "" {
		return "", fmt.Errorf("name and provider are required")
	}
	lc, err := loadLaunchConfig(ac.cfgDir)
	if err != nil {
		return "", err
	}
	ap, name, err := resolveAgentForEdit(lc, name)
	if err != nil {
		return "", err
	}
	pc := lc.Providers[provider]
	if pc == nil {
		return "", fmt.Errorf("provider %q is not configured (see /model or `tenant model list`)", provider)
	}
	effective := strings.TrimSpace(modelID)
	if effective == "" {
		effective = pc.Model
	}
	if effective == "" {
		if pk, ok := providerKinds[pc.Kind]; ok {
			effective = pk.DefaultModel
		}
	}
	if effective == "" {
		return "", fmt.Errorf("provider %q has no Model and no override was given — pass a model explicitly", provider)
	}
	ap.Provider = provider
	ap.Model = strings.TrimSpace(modelID)
	if err := lc.Save(ac.cfgDir); err != nil {
		return "", err
	}
	ac.publishRuntime(lc.Agents)
	return fmt.Sprintf("agent %q → %s/%s (next spawn uses the new model)", name, provider, effective), nil
}

func (ac *agentControl) SetSoul(name, soulText string) (string, error) {
	ac.mu.Lock()
	defer ac.mu.Unlock()
	name = strings.TrimSpace(name)
	if name == "" {
		return "", fmt.Errorf("agent name is required")
	}
	lc, err := loadLaunchConfig(ac.cfgDir)
	if err != nil {
		return "", err
	}
	ap, name, err := resolveAgentForEdit(lc, name)
	if err != nil {
		return "", err
	}
	ap.Soul = strings.TrimSpace(soulText)
	if err := lc.Save(ac.cfgDir); err != nil {
		return "", err
	}
	ac.publishRuntime(lc.Agents)
	if ap.Soul == "" {
		return fmt.Sprintf("agent %q: soul cleared (falls back to role-stamped base soul)", name), nil
	}
	return fmt.Sprintf("agent %q: soul updated (%d chars)", name, len(ap.Soul)), nil
}

func (ac *agentControl) Remove(name string) (string, error) {
	ac.mu.Lock()
	defer ac.mu.Unlock()
	name = strings.TrimSpace(name)
	if name == "" {
		return "", fmt.Errorf("agent name is required")
	}
	lc, err := loadLaunchConfig(ac.cfgDir)
	if err != nil {
		return "", err
	}
	if lc.Agents[name] == nil {
		if builtinAgentProfiles()[name] != nil {
			return "", fmt.Errorf("%q is a built-in specialist (read-only); add a profile of the same name to override it", name)
		}
		return "", fmt.Errorf("no agent named %q", name)
	}
	delete(lc.Agents, name)
	if err := lc.Save(ac.cfgDir); err != nil {
		return "", err
	}
	ac.publishRuntime(lc.Agents)
	return fmt.Sprintf("removed agent %q", name), nil
}

func (ac *agentControl) Show(name string) (tui.AgentDetail, error) {
	ac.mu.Lock()
	defer ac.mu.Unlock()
	name = strings.TrimSpace(name)
	lc, err := loadLaunchConfig(ac.cfgDir)
	if err != nil {
		return tui.AgentDetail{}, err
	}
	ap := lc.Agents[name]
	if ap == nil {
		ap = effectiveAgents(lc)[name]
	}
	if ap == nil {
		return tui.AgentDetail{}, fmt.Errorf("no agent named %q", name)
	}
	pc := lc.Providers[ap.Provider]
	mdl := ap.Model
	if mdl == "" && pc != nil {
		mdl = pc.Model
	}
	if mdl == "" && pc != nil {
		if pk, ok := providerKinds[pc.Kind]; ok {
			mdl = pk.DefaultModel
		}
	}
	if ap.Provider == "" {
		mdl = "(your model)"
	}
	return tui.AgentDetail{
		Name: name, Provider: ap.Provider, Model: mdl,
		Description: ap.Description, Soul: ap.Soul,
	}, nil
}

func (ac *agentControl) publishRuntime(agents map[string]*agentProfile) {
	if ac.rt == nil {
		return
	}
	ac.rt.SetAgentProfiles(effectiveAgents(&launchConfig{Agents: agents}))
}

func safeAgentName(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		ok := (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') ||
			(r >= '0' && r <= '9') || r == '-' || r == '_'
		if !ok {
			return false
		}
	}
	return true
}

func cmdAgents(_ context.Context, args []string) error {
	c, args, err := agentDirs(args)
	if err != nil {
		return err
	}
	if len(args) == 0 {
		return cmdAgentsList(c, nil)
	}
	sub := args[0]
	rest := args[1:]
	switch strings.ToLower(sub) {
	case "list", "ls":
		return cmdAgentsList(c, rest)
	case "add", "set":
		return cmdAgentsAdd(c, rest)
	case "remove", "rm", "delete":
		return cmdAgentsRemove(c, rest)
	case "show":
		return cmdAgentsShow(c, rest)
	case "soul":
		return cmdAgentsSoul(c, rest)
	case "rename", "mv":
		return cmdAgentsRename(c, rest)
	case "model":
		return cmdAgentsModel(c, rest)
	default:
		return fmt.Errorf("usage: tenant agents [list|add|model|rename|soul|show|remove]")
	}
}

func agentDirs(args []string) (*commonFlags, []string, error) {
	c := &commonFlags{}
	var rest []string
	for i := 0; i < len(args); i++ {
		name, val, hasVal := strings.Cut(strings.TrimLeft(args[i], "-"), "=")
		if !strings.HasPrefix(args[i], "-") || (name != "config" && name != "data") {
			rest = append(rest, args[i])
			continue
		}
		if !hasVal {
			if i++; i == len(args) {
				return nil, nil, fmt.Errorf("--%s needs a directory", name)
			}
			val = args[i]
		}
		if name == "config" {
			c.cfgDir = val
		} else {
			c.dataDir = val
		}
	}
	return c, rest, c.resolveDirs()
}

func cmdAgentsList(c *commonFlags, _ []string) error {
	ac := &agentControl{cfgDir: c.cfgDir}
	rows, err := ac.List()
	if err != nil {
		return err
	}
	if len(rows) == 0 {
		fmt.Println("no named agents configured — try `tenant agents add <name> --provider <id>`")
		return nil
	}
	for _, r := range rows {
		mark := "✓"
		if !r.Valid {
			mark = "⚠"
		}
		soul := ""
		if r.HasSoul {
			soul = " [has soul]"
		}
		desc := ""
		if r.Description != "" {
			desc = " — " + r.Description
		}
		fmt.Printf("  %s %-20s  %s/%s%s%s\n", mark, r.Name, r.Provider, r.Model, soul, desc)
	}
	return nil
}

func cmdAgentsAdd(c *commonFlags, args []string) error {
	if len(args) < 1 {
		return fmt.Errorf("usage: tenant agents add <name> <provider> [model] [--description \"...\"] [--soul \"...\"]\n   or: tenant agents add <name> --provider <id> [--model X] [--description ...] [--soul ...]")
	}
	name := args[0]
	rest := args[1:]
	provider, model, desc, soul := "", "", "", ""
	var positionals []string
	for i := 0; i < len(rest); i++ {
		switch rest[i] {
		case "--provider", "-p":
			i++
			if i < len(rest) {
				provider = rest[i]
			}
		case "--model", "-m":
			i++
			if i < len(rest) {
				model = rest[i]
			}
		case "--description", "-d":
			i++
			if i < len(rest) {
				desc = rest[i]
			}
		case "--soul":
			i++
			if i < len(rest) {
				soul = rest[i]
			}
		default:
			positionals = append(positionals, rest[i])
		}
	}
	if provider == "" && len(positionals) >= 1 {
		provider = positionals[0]
		positionals = positionals[1:]
	}
	if model == "" && len(positionals) >= 1 {
		model = positionals[0]
	}
	ac := &agentControl{cfgDir: c.cfgDir}
	status, err := ac.Add(name, provider, model, desc, soul)
	if err != nil {
		return err
	}
	fmt.Println(status)
	return nil
}

func cmdAgentsRemove(c *commonFlags, args []string) error {
	if len(args) < 1 {
		return fmt.Errorf("usage: tenant agents remove <name>")
	}
	ac := &agentControl{cfgDir: c.cfgDir}
	status, err := ac.Remove(args[0])
	if err != nil {
		return err
	}
	fmt.Println(status)
	return nil
}

func cmdAgentsShow(c *commonFlags, args []string) error {
	if len(args) < 1 {
		return fmt.Errorf("usage: tenant agents show <name>")
	}
	ac := &agentControl{cfgDir: c.cfgDir}
	d, err := ac.Show(args[0])
	if err != nil {
		return err
	}
	fmt.Printf("name:        %s\nprovider:    %s\nmodel:       %s\ndescription: %s\n",
		d.Name, d.Provider, d.Model, d.Description)
	if d.Soul != "" {
		fmt.Printf("\n--- soul ---\n%s\n", d.Soul)
	}
	return nil
}

func cmdAgentsSoul(c *commonFlags, args []string) error {
	if len(args) < 2 {
		return fmt.Errorf("usage: tenant agents soul <name> <markdown...>  (use \"\" to clear)")
	}
	ac := &agentControl{cfgDir: c.cfgDir}
	status, err := ac.SetSoul(args[0], strings.Join(args[1:], " "))
	if err != nil {
		return err
	}
	fmt.Println(status)
	return nil
}

func cmdAgentsRename(c *commonFlags, args []string) error {
	if len(args) < 2 {
		return fmt.Errorf("usage: tenant agents rename <old> <new>")
	}
	ac := &agentControl{cfgDir: c.cfgDir}
	status, err := ac.Rename(args[0], args[1])
	if err != nil {
		return err
	}
	fmt.Println(status)
	return nil
}

func cmdAgentsModel(c *commonFlags, args []string) error {
	if len(args) < 2 {
		return fmt.Errorf("usage: tenant agents model <name> <provider> [model]")
	}
	ac := &agentControl{cfgDir: c.cfgDir}
	mdl := ""
	if len(args) >= 3 {
		mdl = args[2]
	}
	status, err := ac.SetModel(args[0], args[1], mdl)
	if err != nil {
		return err
	}
	fmt.Println(status)
	return nil
}
