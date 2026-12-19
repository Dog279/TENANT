package main

import (
	"context"
	"log/slog"
	"strings"

	"tenant/internal/improve"
	"tenant/internal/model"
)

func improveProposerRouter(profile string, main *model.Router, agents map[string]*agentProfile,
	lc *launchConfig, cfgDir string, sharedEmbed model.Profile, log *slog.Logger) (router *model.Router, modelID string) {

	if log == nil {
		log = slog.Default()
	}
	if strings.TrimSpace(profile) == "" {
		return main, ""
	}
	if lc == nil || agents == nil {
		improve.ProposerFallback.Log(context.Background(), "profile", profile, "reason", "no launch config is available")
		return main, ""
	}

	ap := agents[profile]
	if ap == nil {
		for name, p := range agents {
			if strings.EqualFold(name, profile) {
				ap = p
				break
			}
		}
	}
	if ap == nil {
		improve.ProposerFallback.Log(context.Background(), "profile", profile, "reason", "no agent profile has that name")
		return main, ""
	}
	if ap.Provider == "" {
		return main, ""
	}

	pinned, err := buildProfileRouter(profile, ap, lc, cfgDir, sharedEmbed, log)
	if err != nil || pinned == nil {
		improve.ProposerFallback.Log(context.Background(), "profile", profile, "reason", "its model could not be set up", "err", err)
		return main, ""
	}

	modelID = ap.Model
	if p, perr := pinned.ForRole(model.RoleSummarizer); perr == nil && p.Model != "" {
		modelID = p.Model
	}
	return pinned, modelID
}
