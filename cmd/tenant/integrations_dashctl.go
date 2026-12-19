package main

import "tenant/internal/dashboard"

type dashIntegrations struct{ c *skillCfgControl }

func (d dashIntegrations) Integrations() []dashboard.IntegrationView {
	in := d.c.SkillList()
	out := make([]dashboard.IntegrationView, 0, len(in))
	for _, s := range in {
		if s.Legacy {
			continue
		}
		out = append(out, dashboard.IntegrationView{
			ID:         s.ID,
			Label:      s.Label,
			Configured: s.Configured,
			Enabled:    s.Enabled,
			SetupHint:  s.SetupHint,
		})
	}
	return out
}

func (d dashIntegrations) Fields(id string) ([]dashboard.IntegrationField, error) {
	in, err := d.c.SkillFields(id)
	if err != nil {
		return nil, err
	}
	out := make([]dashboard.IntegrationField, 0, len(in))
	for _, f := range in {
		out = append(out, dashboard.IntegrationField{
			Key:          f.Key,
			Prompt:       f.Prompt,
			Secret:       f.Secret,
			Required:     f.Required,
			Default:      f.Default,
			Options:      f.Options,
			OptionLabels: f.OptionLabels,
		})
	}
	return out, nil
}

func (d dashIntegrations) Configure(id string, values map[string]string) (string, error) {
	args := []string{id}
	for k, v := range values {
		args = append(args, k+"="+v)
	}
	return d.c.SkillConfigure(args, true)
}

func (d dashIntegrations) Probe(id string) (string, error) { return d.c.SkillProbe(id) }

func (d dashIntegrations) Disconnect(id string) (string, error) {
	fields, err := d.c.SkillFields(id)
	if err != nil {
		return "", err
	}
	field := ""
	for _, f := range fields {
		if f.Required {
			field = f.Key
			break
		}
	}
	if field == "" && len(fields) > 0 {
		field = fields[0].Key
	}
	return d.c.SkillClear(id, field)
}
