package config

import (
	"fmt"
	"strings"
	"time"

	"tenant/internal/model"
)

func (h *HealthGating) ModelConfig() model.HealthConfig {
	if h == nil || h.SlowThresholdMS <= 0 {
		return model.HealthConfig{}
	}
	cfg := model.HealthConfig{
		SlowThreshold: time.Duration(h.SlowThresholdMS) * time.Millisecond,
		MinSamples:    h.MinSamples,
		Alpha:         h.Alpha,
	}
	if h.CooldownMS > 0 {
		cfg.Cooldown = time.Duration(h.CooldownMS) * time.Millisecond
	}
	return cfg
}

func (h *HealthGating) Problems() []string {
	if h == nil || h.SlowThresholdMS <= 0 {
		return nil
	}
	var out []string
	if h.MinSamples < 0 {
		out = append(out, fmt.Sprintf("min_samples %d is negative; using 5", h.MinSamples))
	}
	if h.Alpha < 0 || h.Alpha > 1 {
		out = append(out, fmt.Sprintf("alpha %g is outside (0,1]; using 0.3", h.Alpha))
	}
	if h.CooldownMS < 0 {
		out = append(out, fmt.Sprintf("cooldown_ms %d is negative; using 30s", h.CooldownMS))
	}
	return out
}

func LooksLikeURL(s string) bool {
	s = strings.ToLower(strings.TrimSpace(s))
	return strings.HasPrefix(s, "http://") || strings.HasPrefix(s, "https://")
}

func SafeDisplayEndpoint(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return "(unset)"
	}
	if LooksLikeURL(s) {
		return s
	}
	if s == ClaudeCodeAutoEndpoint {
		return s
	}
	return "[redacted — non-URL endpoint, see `tenant doctor`]"
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}
