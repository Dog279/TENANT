package main

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"tenant/internal/tui"
)

type skillKind struct {
	ID           string
	Label        string
	Fields       []skillKindField
	Probe        skillProbe
	SetupHint    string
	Wired        bool
	ProbeTimeout time.Duration
}

type skillProbe func(ctx context.Context, creds *credentials, settings map[string]string, save func() error) (identity string, err error)

type skillKindField struct {
	Key          string
	Prompt       string
	Secret       bool
	Required     bool
	Validate     func(string) error
	Default      string
	Options      []string
	OptionLabels []string
	ShowIf       func(values map[string]string) bool
	NoteAfter    func(value string) (msg string, abort bool)
}

var skillKinds = map[string]skillKind{}

type skillCfgControl struct {
	mu     sync.Mutex
	cfgDir string

	kinds map[string]skillKind

	setPluginEnabled func(label string, on bool) (int, string, error)

	onDiscordConfigured func(token, operatorID string) error

	onTelegramConfigured func(token, operatorID string) error

	surface string
}

func newSkillCfgControl(cfgDir string, kinds map[string]skillKind, setPluginEnabled func(string, bool) (int, string, error), mcpConnect ...atlassianMCPConnector) *skillCfgControl {
	if kinds == nil {
		kinds = map[string]skillKind{}
	}
	var connect atlassianMCPConnector
	if len(mcpConnect) > 0 {
		connect = mcpConnect[0]
	}
	for _, d := range plugins().All() {
		if k, ok := kinds[d.ID]; ok && d.AdaptConfigure != nil {
			kinds[d.ID] = d.AdaptConfigure(k, configureHost{cfgDir: cfgDir, mcpConnect: connect})
		}
	}
	return &skillCfgControl{cfgDir: cfgDir, kinds: kinds, setPluginEnabled: setPluginEnabled, surface: surfaceDashboard}
}

func (sc *skillCfgControl) SkillList() []tui.SkillConfigInfo {
	sc.mu.Lock()
	defer sc.mu.Unlock()
	out := make([]tui.SkillConfigInfo, 0, len(sc.kinds)+len(setupOnlyKinds()))
	seenIDs := map[string]bool{}
	for id, k := range sc.kinds {
		out = append(out, tui.SkillConfigInfo{
			ID:         id,
			Label:      k.Label,
			Configured: sc.isConfigured(id, k),
			Enabled:    sc.isEnabled(id),
			Legacy:     false,
			SetupHint:  k.SetupHint,
		})
		seenIDs[id] = true
	}
	for id, k := range setupOnlyKinds() {
		if seenIDs[id] {
			continue
		}
		out = append(out, tui.SkillConfigInfo{
			ID:     id,
			Label:  k.Label,
			Legacy: true,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func (sc *skillCfgControl) SkillShow(id string) (string, error) {
	sc.mu.Lock()
	defer sc.mu.Unlock()
	k, ok := sc.kinds[id]
	if !ok {
		if wk, isLocal := setupOnlyKinds()[id]; isLocal {
			return fmt.Sprintf("%s — %s\n  (wizard-only — configure via `tenant setup`)", id, wk.Label), nil
		}
		return "", fmt.Errorf("no skill named %q (use /skill list to see available skills)", id)
	}
	lc, err := loadLaunchConfig(sc.cfgDir)
	if err != nil {
		return "", err
	}
	creds, _ := loadCredentials(sc.cfgDir)
	var b strings.Builder
	fmt.Fprintf(&b, "%s — %s\n", id, k.Label)
	fmt.Fprintf(&b, "  state: %s\n", sc.stateLabel(id, k, lc))
	if k.SetupHint != "" {
		fmt.Fprintf(&b, "  hint:  %s\n", k.SetupHint)
	}
	b.WriteString("  fields:\n")
	for _, f := range k.Fields {
		val := sc.fieldValue(id, f, lc, creds)
		display := val
		if f.Secret && val != "" {
			display = maskSecret(val)
		}
		if val == "" {
			display = "(not set)"
		}
		req := ""
		if f.Required {
			req = " (required)"
		} else {
			req = " (optional)"
		}
		secret := ""
		if f.Secret {
			secret = " secret"
		}
		fmt.Fprintf(&b, "    • %s%s%s — %s\n", f.Key, secret, req, display)
	}
	return strings.TrimRight(b.String(), "\n"), nil
}

func (sc *skillCfgControl) SkillConfigure(args []string, noEnable bool) (string, error) {
	if len(args) == 0 {
		return "", errors.New("usage: /skill configure <id> <value>   |   /skill configure <id> key=value [key=value …]")
	}
	id := args[0]
	rest := args[1:]

	sc.mu.Lock()
	defer sc.mu.Unlock()

	k, ok := sc.kinds[id]
	if !ok {
		if _, isLocal := setupOnlyKinds()[id]; isLocal {
			return "", fmt.Errorf("%q is a wizard-only skill — configure it via `tenant setup`", id)
		}
		return "", fmt.Errorf("no skill named %q (use /skill list to see available skills)", id)
	}
	if !k.Wired {
		return "", fmt.Errorf("%s is in the catalog but its backend is not yet implemented", k.Label)
	}

	values, err := parseConfigureArgs(k, rest)
	if err != nil {
		return "", err
	}

	var validationErrs []string
	for _, f := range k.Fields {
		if f.ShowIf != nil && !f.ShowIf(values) {
			continue
		}
		v, given := values[f.Key]
		if !given {
			pre := sc.fieldValueByKey(id, f)
			if pre != "" {
				continue
			}
			if f.Default != "" {
				v = f.Default
				given = true
				values[f.Key] = v
			} else if f.Required {
				validationErrs = append(validationErrs, fmt.Sprintf("missing required field %q (prompt: %s)", f.Key, f.Prompt))
				continue
			} else {
				continue
			}
		}
		if f.Validate != nil {
			if err := f.Validate(v); err != nil {
				validationErrs = append(validationErrs, fmt.Sprintf("field %q: %v", f.Key, err))
			}
		}
	}
	if len(validationErrs) > 0 {
		return "", fmt.Errorf("validation failed:\n  - %s", strings.Join(validationErrs, "\n  - "))
	}

	lc, err := loadLaunchConfig(sc.cfgDir)
	if err != nil {
		return "", err
	}
	creds, _ := loadCredentials(sc.cfgDir)
	if lc.Skills == nil {
		lc.Skills = map[string]*skillConfig{}
	}
	sk := lc.Skills[id]
	if sk == nil {
		sk = &skillConfig{Settings: map[string]string{}}
	}
	if sk.Settings == nil {
		sk.Settings = map[string]string{}
	}
	for _, f := range k.Fields {
		v, given := values[f.Key]
		if !given {
			continue
		}
		if f.Secret {
			creds.Set(skillSecretID(id, f.Key), v)
		} else {
			sk.Settings[f.Key] = v
		}
	}
	lc.Skills[id] = sk

	if err := saveCredentials(sc.cfgDir, creds, sc.surface); err != nil {
		return "", fmt.Errorf("save credentials.json: %w", err)
	}

	if err := lc.Save(sc.cfgDir); err != nil {
		return "", fmt.Errorf("save config.json (credentials were written, retry the configure to align): %w", err)
	}

	var out strings.Builder
	fmt.Fprintf(&out, "✓ configured %s\n", id)
	if k.Probe == nil {
		if !noEnable {
			if msg, err := sc.tryAutoEnable(id); err != nil {
				fmt.Fprintf(&out, "  ! %s\n", err.Error())
			} else if msg != "" {
				fmt.Fprintf(&out, "  ✓ %s\n", msg)
			}
		}
		return strings.TrimRight(out.String(), "\n"), nil
	}

	identity, probeErr := sc.runProbeWithSave(k, creds, sk.Settings)
	if probeErr != nil {
		fmt.Fprintf(&out, "  ! probe FAILED — credentials stored but unverified: %v\n", probeErr)
		fmt.Fprintf(&out, "  → run `/skill probe %s` to retry, or `/skill clear %s <field>` to undo\n", id, id)
		return strings.TrimRight(out.String(), "\n"), nil
	}
	fmt.Fprintf(&out, "  ✓ probe OK — %s\n", identity)

	d, declared := plugins().Get(id)
	selfEnabled := declared && d.SelfEnables != nil && d.SelfEnables(sk.Settings)
	if !noEnable && !selfEnabled {
		if msg, err := sc.tryAutoEnable(id); err != nil {
			fmt.Fprintf(&out, "  ! %s\n", err.Error())
		} else if msg != "" {
			fmt.Fprintf(&out, "  ✓ %s\n", msg)
		}
	}
	if declared && d.OnConfigured != nil {
		d.OnConfigured(sc, lc, creds, &out)
	}
	return strings.TrimRight(out.String(), "\n"), nil
}

func (sc *skillCfgControl) SkillFields(id string) ([]tui.SkillField, error) {
	sc.mu.Lock()
	defer sc.mu.Unlock()
	k, ok := sc.kinds[id]
	if !ok {
		return nil, fmt.Errorf("no skill named %q in the new catalog", id)
	}
	out := make([]tui.SkillField, 0, len(k.Fields))
	for _, f := range k.Fields {
		out = append(out, tui.SkillField{
			Key: f.Key, Prompt: f.Prompt, Secret: f.Secret,
			Required: f.Required, Default: f.Default,
			Options: f.Options, OptionLabels: f.OptionLabels,
			ShowIf: f.ShowIf, NoteAfter: f.NoteAfter,
		})
	}
	return out, nil
}

func (sc *skillCfgControl) SkillProbe(id string) (string, error) {
	sc.mu.Lock()
	defer sc.mu.Unlock()
	k, ok := sc.kinds[id]
	if !ok {
		return "", fmt.Errorf("no skill named %q in the new catalog (legacy skills can't be probed yet)", id)
	}
	if k.Probe == nil {
		return fmt.Sprintf("%s has no probe — skipping", id), nil
	}
	lc, err := loadLaunchConfig(sc.cfgDir)
	if err != nil {
		return "", err
	}
	creds, _ := loadCredentials(sc.cfgDir)
	settings := map[string]string{}
	if lc.Skills != nil && lc.Skills[id] != nil && lc.Skills[id].Settings != nil {
		settings = lc.Skills[id].Settings
	}
	identity, err := sc.runProbeWithSave(k, creds, settings)
	if err != nil {
		return fmt.Sprintf("✗ %s probe failed: %v", id, err), nil
	}
	return fmt.Sprintf("✓ %s probe OK — %s", id, identity), nil
}

func (sc *skillCfgControl) SkillClear(id, fieldKey string) (string, error) {
	sc.mu.Lock()
	defer sc.mu.Unlock()
	k, ok := sc.kinds[id]
	if !ok {
		return "", fmt.Errorf("no skill named %q in the new catalog", id)
	}
	var field *skillKindField
	for i := range k.Fields {
		if k.Fields[i].Key == fieldKey {
			field = &k.Fields[i]
			break
		}
	}
	if field == nil {
		return "", fmt.Errorf("no field %q on skill %q (use /skill show %s)", fieldKey, id, id)
	}

	lc, err := loadLaunchConfig(sc.cfgDir)
	if err != nil {
		return "", err
	}
	creds, _ := loadCredentials(sc.cfgDir)
	if field.Secret {
		delete(creds.Secrets, skillSecretID(id, fieldKey))
	} else if lc.Skills != nil && lc.Skills[id] != nil && lc.Skills[id].Settings != nil {
		delete(lc.Skills[id].Settings, fieldKey)
	}

	disabled := false
	if field.Required && lc.Skills != nil && lc.Skills[id] != nil && lc.Skills[id].Enabled {
		lc.Skills[id].Enabled = false
		disabled = true
	}

	if err := saveCredentials(sc.cfgDir, creds, sc.surface); err != nil {
		return "", fmt.Errorf("save credentials.json: %w", err)
	}
	if err := lc.Save(sc.cfgDir); err != nil {
		return "", fmt.Errorf("save config.json (credentials were updated, retry the clear to align): %w", err)
	}

	if disabled && sc.setPluginEnabled != nil {
		_, _, _ = sc.setPluginEnabled(id, false)
	}

	msg := fmt.Sprintf("cleared %s.%s", id, fieldKey)
	if disabled {
		msg += " (skill disabled — required field)"
	}
	return msg, nil
}

func (sc *skillCfgControl) runProbeWithSave(k skillKind, creds *credentials, settings map[string]string) (string, error) {
	if k.Probe == nil {
		return "", errors.New("no probe defined")
	}
	timeout := k.ProbeTimeout
	if timeout == 0 {
		timeout = 5 * time.Second
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	save := func() error { return saveCredentials(sc.cfgDir, creds, sc.surface) }
	done := make(chan struct {
		identity string
		err      error
	}, 1)
	go func() {
		id, err := k.Probe(ctx, creds, settings, save)
		done <- struct {
			identity string
			err      error
		}{id, err}
	}()
	select {
	case r := <-done:
		return r.identity, r.err
	case <-ctx.Done():
		return "", fmt.Errorf("probe timed out after %v (the probe function did not honor ctx.Done — file a bug for skill %q)", timeout, k.ID)
	}
}

func runProbe(k skillKind, creds *credentials, settings map[string]string) (string, error) {
	if k.Probe == nil {
		return "", errors.New("no probe defined")
	}
	timeout := k.ProbeTimeout
	if timeout == 0 {
		timeout = 5 * time.Second
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	done := make(chan struct {
		identity string
		err      error
	}, 1)
	go func() {
		id, err := k.Probe(ctx, creds, settings, func() error { return nil })
		done <- struct {
			identity string
			err      error
		}{id, err}
	}()
	select {
	case r := <-done:
		return r.identity, r.err
	case <-ctx.Done():
		return "", fmt.Errorf("probe timed out after %v (the probe function did not honor ctx.Done — file a bug for skill %q)", timeout, k.ID)
	}
}

func (sc *skillCfgControl) tryAutoEnable(id string) (string, error) {
	if sc.setPluginEnabled == nil {
		return "", nil
	}
	n, _, err := sc.setPluginEnabled(id, true)
	if err != nil {
		return "", fmt.Errorf("auto-enable failed: %v", err)
	}
	if n == 0 {
		return "", fmt.Errorf("no %q plugin wired into this build — config saved, but no tools are available to enable", id)
	}
	return fmt.Sprintf("enabled %d tool(s) in skill %q", n, id), nil
}

func parseConfigureArgs(k skillKind, args []string) (map[string]string, error) {
	if len(args) == 0 {
		return map[string]string{}, nil
	}
	hasKV := false
	hasPositional := false
	for _, a := range args {
		if strings.Contains(a, "=") {
			hasKV = true
		} else {
			hasPositional = true
		}
	}
	if hasKV && hasPositional {
		return nil, errors.New("mix of positional and key=value args is not supported — use one form")
	}
	if hasPositional {
		if len(args) != 1 {
			return nil, fmt.Errorf("positional form takes exactly one value; got %d args", len(args))
		}
		if len(k.Fields) != 1 {
			fieldKeys := make([]string, len(k.Fields))
			for i, f := range k.Fields {
				fieldKeys[i] = f.Key
			}
			return nil, fmt.Errorf("skill %q has %d fields (%s) — use key=value form", k.ID, len(k.Fields), strings.Join(fieldKeys, ", "))
		}
		return map[string]string{k.Fields[0].Key: args[0]}, nil
	}
	out := map[string]string{}
	knownFields := map[string]bool{}
	for _, f := range k.Fields {
		knownFields[f.Key] = true
	}
	for _, a := range args {
		i := strings.IndexByte(a, '=')
		key := strings.TrimSpace(a[:i])
		val := strings.TrimSpace(a[i+1:])
		if !knownFields[key] {
			expected := make([]string, len(k.Fields))
			for i, f := range k.Fields {
				expected[i] = f.Key
			}
			return nil, fmt.Errorf("unknown field %q for skill %q — expected: %s", key, k.ID, strings.Join(expected, ", "))
		}
		out[key] = val
	}
	return out, nil
}

func maskSecret(s string) string {
	if len(s) < 7 {
		return "***"
	}
	return s[:3] + "…" + s[len(s)-3:]
}

func (sc *skillCfgControl) isConfigured(id string, k skillKind) bool {
	lc, err := loadLaunchConfig(sc.cfgDir)
	if err != nil {
		return false
	}
	creds, _ := loadCredentials(sc.cfgDir)
	var saved map[string]string
	if lc.Skills != nil && lc.Skills[id] != nil {
		saved = lc.Skills[id].Settings
	}
	for _, f := range k.Fields {
		if !f.Required || (f.ShowIf != nil && !f.ShowIf(saved)) {
			continue
		}
		v := ""
		if f.Secret {
			v = creds.Get(skillSecretID(id, f.Key))
		} else if lc.Skills != nil && lc.Skills[id] != nil && lc.Skills[id].Settings != nil {
			v = lc.Skills[id].Settings[f.Key]
		}
		if v == "" {
			return false
		}
	}
	return true
}

func (sc *skillCfgControl) isEnabled(id string) bool {
	lc, err := loadLaunchConfig(sc.cfgDir)
	if err != nil || lc.Skills == nil || lc.Skills[id] == nil {
		return false
	}
	return lc.Skills[id].Enabled
}

func (sc *skillCfgControl) stateLabel(id string, k skillKind, lc *launchConfig) string {
	configured := sc.isConfigured(id, k)
	enabled := lc.Skills != nil && lc.Skills[id] != nil && lc.Skills[id].Enabled
	switch {
	case !configured:
		return "unconfigured"
	case configured && !enabled:
		return "configured, disabled"
	case configured && enabled:
		return "configured, enabled"
	}
	return "unknown"
}

func (sc *skillCfgControl) fieldValue(id string, f skillKindField, lc *launchConfig, creds *credentials) string {
	if f.Secret {
		return creds.Get(skillSecretID(id, f.Key))
	}
	if lc.Skills == nil || lc.Skills[id] == nil || lc.Skills[id].Settings == nil {
		return ""
	}
	return lc.Skills[id].Settings[f.Key]
}

func (sc *skillCfgControl) fieldValueByKey(id string, f skillKindField) string {
	lc, err := loadLaunchConfig(sc.cfgDir)
	if err != nil {
		return ""
	}
	creds, _ := loadCredentials(sc.cfgDir)
	return sc.fieldValue(id, f, lc, creds)
}

func validateNonEmpty(name string) func(string) error {
	return func(s string) error {
		if strings.TrimSpace(s) == "" {
			return fmt.Errorf("%s is required", name)
		}
		return nil
	}
}

func validateOneOf(allowed ...string) func(string) error {
	return func(s string) error {
		s = strings.TrimSpace(s)
		for _, a := range allowed {
			if s == a {
				return nil
			}
		}
		return fmt.Errorf("must be one of: %s (got %q)", strings.Join(allowed, ", "), s)
	}
}
