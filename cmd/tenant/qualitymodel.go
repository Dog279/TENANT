package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"time"

	"tenant/internal/model"
	"tenant/internal/tui"
)

type qualityModelCtl struct {
	cfgDir  string
	planner string
}

var _ tui.QualityModelControl = qualityModelCtl{}

func resolveQualityKeyEnv(kind, persisted string) string {
	if persisted != "" {
		return persisted
	}
	if pk, ok := providerKinds[kind]; ok && pk.KeyEnv != "" {
		return pk.KeyEnv
	}
	return ""
}

type qualitySetting struct {
	kind, model, endpoint, keyEnv string
	keyMissing                    bool
}

func (j qualityModelCtl) resolved() (js qualitySetting, ok bool) {
	lc, err := loadLaunchConfig(j.cfgDir)
	if err != nil || lc.Improve.QualityModel == "" {
		return js, false
	}
	ic := lc.Improve
	js = qualitySetting{kind: ic.QualityModelKind, model: ic.QualityModel, endpoint: ic.QualityModelEndpoint}
	if js.kind == "" {
		js.kind = "anthropic"
	}
	js.keyEnv = resolveQualityKeyEnv(js.kind, ic.QualityModelKeyEnv)
	js.keyMissing = js.keyEnv != "" && os.Getenv(js.keyEnv) == ""
	return js, true
}

func (j qualityModelCtl) Current() string {
	if js, ok := j.resolved(); ok {
		keyState := "key ready"
		if js.keyMissing {
			keyState = "⚠ $" + js.keyEnv + " not set"
		}
		ep := js.endpoint
		if ep == "" {
			ep = "default endpoint"
		}
		return fmt.Sprintf("Quality model: %s · %q (%s · %s) — grades eval answers for `tenant eval` and the nightly check. /eval model clear for the default.",
			js.kind, js.model, ep, keyState)
	}
	pm := j.planner
	if pm == "" {
		pm = "the planner model"
	}
	return fmt.Sprintf("Quality model: default — %q grades its own answers (zero setup). /eval model set <kind> <model> for a separate grader.", pm)
}

func (j qualityModelCtl) Set(kind, mdl, endpoint string) (string, error) {
	kind = strings.TrimSpace(kind)
	mdl = strings.TrimSpace(mdl)
	endpoint = strings.TrimSpace(endpoint)
	if kind == "" || mdl == "" {
		return "", fmt.Errorf("need a provider kind and a model id (e.g. anthropic claude-opus-4-8)")
	}
	pk, ok := providerKinds[kind]
	if !ok {
		return "", fmt.Errorf("unknown provider kind %q (known: %s)", kind, strings.Join(providerOrder, ", "))
	}
	if !pk.Wired {
		return "", fmt.Errorf("%s is in the catalog but its backend isn't implemented", pk.Label)
	}
	if key, kerr := resolveJudgeKey(kind, ""); kerr == nil {
		if err := tryQualityModel(kind, mdl, endpoint, key); err != nil {
			return "", fmt.Errorf("%s %q did not answer a test call, so nothing was saved: %w", kind, mdl, err)
		}
	}
	lc, err := loadLaunchConfig(j.cfgDir)
	if err != nil {
		return "", err
	}
	lc.Improve.QualityModel = mdl
	lc.Improve.QualityModelKind = kind
	lc.Improve.QualityModelEndpoint = endpoint
	lc.Improve.QualityModelKeyEnv = pk.KeyEnv
	if err := lc.Save(j.cfgDir); err != nil {
		return "", err
	}
	msg := fmt.Sprintf("Quality model set → %s %q grades eval answers.", kind, mdl)
	if pk.KeyEnv != "" && os.Getenv(pk.KeyEnv) == "" {
		msg += fmt.Sprintf(" ⚠ set $%s before the next eval — the Quality model needs it.", pk.KeyEnv)
	}
	return msg, nil
}

var tryQualityModel = func(kind, mdl, endpoint, key string) error {
	r := model.NewRouter(model.NewEmptyRegistry(), slog.Default())
	if err := attachJudge(r, kind, endpoint, mdl, key); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	llm, _, err := r.LLMForRole(ctx, model.RoleJudge)
	if err != nil {
		return err
	}
	_, err = llm.Generate(ctx, model.GenerateRequest{
		Messages:  []model.Message{{Role: "user", Content: "Reply with the single word OK."}},
		MaxTokens: 16,
	})
	return err
}

func (j qualityModelCtl) Clear() error {
	lc, err := loadLaunchConfig(j.cfgDir)
	if err != nil {
		return err
	}
	lc.Improve.QualityModel = ""
	lc.Improve.QualityModelKind = ""
	lc.Improve.QualityModelEndpoint = ""
	lc.Improve.QualityModelKeyEnv = ""
	return lc.Save(j.cfgDir)
}
