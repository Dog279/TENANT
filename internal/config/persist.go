package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"tenant/internal/fsperm"
)

func Path(cfgDir string) string { return filepath.Join(cfgDir, "config.json") }

func Load(cfgDir string) (*Launch, error) {
	lc, err := Read(cfgDir)
	if errors.Is(err, fs.ErrNotExist) {
		return &Launch{}, nil
	}
	return lc, err
}

func Read(cfgDir string) (*Launch, error) {
	lc := &Launch{}
	b, err := os.ReadFile(Path(cfgDir))
	if err != nil {
		return lc, err
	}
	if err := json.Unmarshal(b, lc); err != nil {
		return &Launch{}, fmt.Errorf("config.json corrupt%s: %w", at(b, err), err)
	}
	lc.Migrate()
	if lc.Gateway.Mode == "both" {
		lc.Gateway.Mode = "sse"
	}
	lc.SanitizeEndpoints()
	if _, err := ResolveRoute(lc); err != nil {
		return &Launch{}, err
	}
	return lc, nil
}

func at(b []byte, err error) string {
	var off int64
	var syn *json.SyntaxError
	var typ *json.UnmarshalTypeError
	switch {
	case errors.As(err, &syn):
		off = syn.Offset
	case errors.As(err, &typ):
		off = typ.Offset
	default:
		return ""
	}
	before := b[:min(int(off), len(b))]
	line := bytes.Count(before, []byte("\n")) + 1
	col := max(len(before)-bytes.LastIndexByte(before, '\n')-1, 1)
	return fmt.Sprintf(" at line %d, column %d", line, col)
}

func (lc *Launch) SanitizeEndpoints() {
	for _, p := range lc.Providers {
		if p == nil {
			continue
		}
		ep := strings.TrimSpace(p.Endpoint)
		if ep == "" || LooksLikeURL(ep) {
			continue
		}
		if pk, ok := ProviderKinds[p.Kind]; ok && pk.DefaultEndpoint != "" {
			p.Endpoint = pk.DefaultEndpoint
		} else {
			p.Endpoint = ""
		}
	}
}

func (lc *Launch) Migrate() {
	if lc.Providers == nil && (lc.Backend != "" || lc.VLLMEndpoint != "") {
		kind := lc.Backend
		if kind == "" {
			kind = "vllm"
		}
		lc.Providers = map[string]*Provider{
			kind: {
				Kind:     kind,
				Endpoint: lc.VLLMEndpoint,
				Model:    lc.VLLMModel,
				ToolFmt:  lc.VLLMToolFmt,
			},
		}
		lc.Provider = kind
		if lc.EmbedEndpoint != "" || lc.EmbedModel != "" {
			lc.Embed = &Provider{
				Kind:     "ollama",
				Endpoint: lc.EmbedEndpoint,
				Model:    lc.EmbedModel,
				EmbedDim: lc.EmbedDim,
			}
		}
		if lc.SSEAddr != "" {
			lc.Gateway = Gateway{Mode: "sse", SSEAddr: lc.SSEAddr}
		}
	}
	lc.Backend, lc.VLLMEndpoint, lc.VLLMModel, lc.VLLMToolFmt = "", "", "", ""
	lc.EmbedEndpoint, lc.EmbedModel, lc.EmbedDim, lc.SSEAddr = "", "", 0, ""
	lc.migrateJudge()
}

func (lc *Launch) migrateJudge() {
	if l := lc.LegacyJudgeLoop; l != nil {
		if lc.Judge == nil {
			lc.Judge = &Judge{Enabled: l.Enabled, Kind: "clef", Endpoint: l.Endpoint, Model: l.Model, Rounds: l.MaxRounds}
		}
		lc.LegacyJudgeLoop = nil
	}
	ic := &lc.Improve
	if ic.LegacyJudge != "" && ic.QualityModel == "" {
		ic.QualityModel, ic.QualityModelKind, ic.QualityModelEndpoint, ic.QualityModelKeyEnv =
			ic.LegacyJudge, ic.LegacyJudgeKind, ic.LegacyJudgeEndpoint, ic.LegacyJudgeKeyEnv
	}
	ic.LegacyJudge, ic.LegacyJudgeKind, ic.LegacyJudgeEndpoint, ic.LegacyJudgeKeyEnv = "", "", "", ""
}

func (lc *Launch) Save(cfgDir string) error {
	if _, err := ResolveRoute(lc); err != nil {
		return err
	}
	lc.SchemaVersion = CurrentSchemaVersion
	b, err := json.MarshalIndent(lc, "", "  ")
	if err != nil {
		return err
	}
	if err := fsperm.MkdirAll(cfgDir); err != nil {
		return err
	}
	return saveAudited(Path(cfgDir), b)
}

func (lc *Launch) Active() *Provider {
	if lc == nil || lc.Provider == "" || lc.Providers == nil {
		return nil
	}
	return lc.Providers[lc.Provider]
}

func Persist(cfgDir string, mem *Launch, fn func(*Launch)) error {
	if mem != nil {
		fn(mem)
	}
	fresh, err := Load(cfgDir)
	if err != nil {
		if mem != nil {
			return mem.Save(cfgDir)
		}
		return err
	}
	fn(fresh)
	return fresh.Save(cfgDir)
}

func AtomicWrite(path string, data []byte) error { return fsperm.Replace(path, data) }
