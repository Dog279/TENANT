package main

import (
	"bufio"
	"fmt"
	"os"
	"strings"
)

func wizardCatalog(cfgDir string) []skillKind {
	var out []skillKind
	for _, d := range setupPlugins() {
		k, ok := skillKinds[d.ID]
		if !ok {
			k = d.Configure()
		}
		if d.AdaptConfigure != nil {
			k = d.AdaptConfigure(k, configureHost{cfgDir: cfgDir})
		}
		out = append(out, k)
	}
	return out
}

const maxWizardFieldAttempts = 3

func configureSkills(in *bufio.Reader, cur map[string]*skillConfig, creds *credentials, cfgDir string) map[string]*skillConfig {
	return configureSkillCatalog(in, cur, creds, wizardCatalog(cfgDir))
}

func configureSkillCatalog(in *bufio.Reader, cur map[string]*skillConfig, creds *credentials, catalog []skillKind) map[string]*skillConfig {
	if cur == nil {
		cur = map[string]*skillConfig{}
	}
	fmt.Fprintln(os.Stderr, "\nSkills / integrations (Enter to skip each):")
	for _, k := range catalog {
		existing := cur[k.ID]
		def := "n"
		if existing != nil && existing.Enabled {
			def = "y"
		}
		if !yes(ask(in, fmt.Sprintf("Enable %s? [y/n]", k.Label), def)) {
			if existing != nil {
				existing.Enabled = false
			}
			continue
		}
		sc := existing
		if sc == nil {
			sc = &skillConfig{Settings: map[string]string{}}
		}
		if sc.Settings == nil {
			sc.Settings = map[string]string{}
		}

		values := map[string]string{}
		for key, v := range sc.Settings {
			values[key] = v
		}
		pendingSecrets := map[string]string{}
		aborted := false
		for _, f := range k.Fields {
			if f.ShowIf != nil && !f.ShowIf(values) {
				continue
			}
			v := askSkillField(in, k.ID, f, creds, sc.Settings, pendingSecrets)
			if v != "" {
				values[f.Key] = v
			}
			if f.NoteAfter != nil {
				msg, abort := f.NoteAfter(v)
				if msg != "" {
					fmt.Fprintf(os.Stderr, "    → %s\n", msg)
				}
				if abort {
					aborted = true
					break
				}
			}
		}
		if aborted {
			if existing != nil {
				existing.Enabled = false
			}
			continue
		}

		sc.Enabled = true
		for secretID, v := range pendingSecrets {
			creds.Set(secretID, v)
		}
		for _, f := range k.Fields {
			if f.Secret {
				continue
			}
			if f.ShowIf != nil && !f.ShowIf(values) {
				continue
			}
			if v, ok := values[f.Key]; ok {
				sc.Settings[f.Key] = strings.TrimSpace(v)
			}
		}
		if k.SetupHint != "" {
			fmt.Fprintf(os.Stderr, "    → %s\n", k.SetupHint)
		}
		if k.Probe != nil && yes(ask(in, fmt.Sprintf("  Verify %s now? [y/N]", k.ID), "n")) {
			if identity, err := runProbe(k, creds, sc.Settings); err != nil {
				fmt.Fprintf(os.Stderr, "    ! probe FAILED — config stored but unverified: %v\n", err)
			} else {
				fmt.Fprintf(os.Stderr, "    ✓ probe OK — %s\n", identity)
			}
		}
		cur[k.ID] = sc
	}
	return cur
}

func askSkillField(in *bufio.Reader, id string, f skillKindField, creds *credentials, settings, pendingSecrets map[string]string) string {
	prompt := "  " + f.Prompt
	if len(f.Options) > 0 {
		prompt += " (" + strings.Join(f.Options, "|") + ")"
	}
	for attempt := 0; attempt < maxWizardFieldAttempts; attempt++ {
		if f.Secret {
			existing := creds.Get(skillSecretID(id, f.Key))
			curDef := ""
			if existing != "" {
				curDef = "(keep saved)"
			}
			raw := ask(in, prompt, curDef)
			if raw == "" || raw == "(keep saved)" {
				return existing
			}
			if f.Validate != nil {
				if err := f.Validate(raw); err != nil {
					fmt.Fprintf(os.Stderr, "    ✗ %v\n", err)
					continue
				}
			}
			pendingSecrets[skillSecretID(id, f.Key)] = raw
			return raw
		}
		def := settings[f.Key]
		if def == "" {
			def = f.Default
		}
		raw := strings.TrimSpace(ask(in, prompt, def))
		if raw == "" {
			if f.Required && def == "" {
				fmt.Fprintf(os.Stderr, "    ✗ %s is required\n", f.Key)
				continue
			}
			return def
		}
		if f.Validate != nil {
			if err := f.Validate(raw); err != nil {
				fmt.Fprintf(os.Stderr, "    ✗ %v\n", err)
				continue
			}
		}
		return raw
	}
	fmt.Fprintf(os.Stderr, "    ! skipping %s after %d invalid attempts\n", f.Key, maxWizardFieldAttempts)
	return ""
}

func skillSecretID(skill, field string) string { return "skill:" + skill + ":" + field }

func yes(s string) bool {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "y", "yes", "true", "1":
		return true
	}
	return false
}

func applyPluginConfig(c *commonFlags, pf *pluginFlags) {
	if c == nil || c.lc == nil || len(c.lc.Skills) == 0 {
		return
	}
	set := c.flagSet()
	for _, d := range plugins().All() {
		sc := c.lc.Skills[d.ID]
		if d.ApplyConfig == nil || sc == nil || !sc.Enabled {
			continue
		}
		id := d.ID
		d.ApplyConfig(pf, savedConfig{settings: sc.Settings, set: set, secret: func(field string) string {
			return resolveSecretWith(c.credentialsLoader(), c.cfgDir, skillSecretID(id, field), authCfg{Stored: true})
		}})
	}
}
