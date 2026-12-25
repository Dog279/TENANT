package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"runtime"
	"strings"

	"tenant/internal/dashboard"
	"tenant/internal/orchestra"
)

type dashAgents struct {
	ac      *agentControl
	service bool
}

func newDashAgents(ac *agentControl) dashboard.AgentControl {
	if ac == nil {
		return nil
	}
	return dashAgents{ac: ac, service: runtime.GOOS == "windows" && runAsService()}
}

func (d dashAgents) Limits() ([]orchestra.LimitRow, error) { return d.ac.limitRows() }

func (d dashAgents) SetLimit(key, value string) (orchestra.LimitRow, error) {
	if _, err := (orchestra.Budgets{}).With(key, value); err != nil {
		return orchestra.LimitRow{}, dashboard.PlainError(err.Error())
	}
	d.ac.mu.Lock()
	defer d.ac.mu.Unlock()
	if _, err := os.Stat(launchConfigPath(d.ac.cfgDir)); errors.Is(err, fs.ErrNotExist) {
		return orchestra.LimitRow{}, dashboard.PlainError("There is no config.json to save this limit in. Run setup on the computer running Tenant first.")
	}
	var row orchestra.LimitRow
	err := persistLaunchConfig(d.ac.cfgDir, nil, func(lc *launchConfig) {
		lc.Budgets, _ = lc.Budgets.With(key, value)
		row, _ = lc.Budgets.LimitRow(key)
	})
	return row, err
}

func (d dashAgents) Agents() ([]dashboard.AgentProfileView, error) {
	rows, err := d.ac.List()
	if err != nil {
		return nil, err
	}
	lc, err := loadLaunchConfig(d.ac.cfgDir)
	if err != nil {
		return nil, err
	}
	builtins := builtinAgentProfiles()
	out := make([]dashboard.AgentProfileView, 0, len(rows))
	for _, r := range rows {
		v := dashboard.AgentProfileView{
			Name: r.Name, Provider: r.Provider, Description: r.Description,
			HasSoul: r.HasSoul, Builtin: r.Builtin, Valid: r.Valid,
			Customized: !r.Builtin && builtins[r.Name] != nil,
		}
		if r.Provider != "" {
			v.Model = r.Model
			if pc := lc.Providers[r.Provider]; pc != nil {
				v.SendsTo = sendsTo(pc.Kind)
			}
		}
		out = append(out, v)
	}
	return out, nil
}

func sendsTo(kind string) string {
	pk, ok := providerKinds[kind]
	if !ok || pk.Local {
		return ""
	}
	if kind == "claudecode" {
		return "Anthropic"
	}
	name, _, _ := strings.Cut(pk.Label, " (")
	return name
}

func (d dashAgents) SendsTo(kind string) string { return sendsTo(kind) }

func (d dashAgents) Soul(name string) (string, error) {
	det, err := d.ac.Show(name)
	return det.Soul, err
}

func (d dashAgents) Add(name, provider, model, description string) error {
	if err := d.nameFree(name, ""); err != nil {
		return err
	}
	_, err := d.ac.Add(name, provider, model, description, "")
	return plainAgentErr(err)
}

func (d dashAgents) SetModel(name, provider, model string) error {
	_, err := d.ac.SetModel(name, provider, model)
	return plainAgentErr(err)
}

func (d dashAgents) SetSoul(name, soul string) error {
	_, err := d.ac.SetSoul(name, soul)
	return plainAgentErr(err)
}

func (d dashAgents) Rename(oldName, newName string) error {
	for n := range builtinAgentProfiles() {
		if strings.EqualFold(n, strings.TrimSpace(oldName)) {
			return dashboard.PlainError("Built-in helpers can't be renamed.")
		}
	}
	if err := d.nameFree(newName, oldName); err != nil {
		return err
	}
	_, err := d.ac.Rename(oldName, newName)
	return plainAgentErr(err)
}

func (d dashAgents) Remove(name string) error {
	_, err := d.ac.Remove(name)
	return plainAgentErr(err)
}

func (d dashAgents) RestartNote() string {
	if d.service {
		return "Run `tenant service restart` from an elevated terminal, or open Services, find Tenant and click Restart."
	}
	return "Run `tenant service restart`."
}

func (d dashAgents) nameFree(name, except string) error {
	rows, err := d.ac.List()
	if err != nil {
		return err
	}
	name = strings.TrimSpace(name)
	for _, r := range rows {
		if strings.EqualFold(r.Name, name) && r.Name != strings.TrimSpace(except) {
			return dashboard.PlainError(fmt.Sprintf("A helper named %s already exists.", r.Name))
		}
	}
	return nil
}

var plainAgentErrs = []struct{ has, say string }{
	{"unsafe characters", "Helper names can use only letters, numbers, dashes and underscores."},
	{"is not configured", "That model provider isn't set up yet. Add it on the Model page."},
	{"has no Model", "That model provider has no default model. Type the model's name."},
	{"built-in specialist", "Built-in helpers can't be removed."},
	{"already exists", "A helper with that name already exists."},
	{"names are the same", "That's already its name."},
}

func plainAgentErr(err error) error {
	if err == nil {
		return nil
	}
	for _, p := range plainAgentErrs {
		if strings.Contains(err.Error(), p.has) {
			return dashboard.PlainError(p.say)
		}
	}
	return err
}
