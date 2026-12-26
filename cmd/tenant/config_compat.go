package main

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"sync"
	"sync/atomic"

	"tenant/internal/config"
	"tenant/internal/orchestra"
)

type (
	launchConfig        = config.Launch
	logsConfig          = config.Logs
	healthGatingConfig  = config.HealthGating
	turnSchedulerConfig = config.TurnScheduler
	providerConfig      = config.Provider
	routeConfig         = config.Route
	routeProviderConfig = config.RouteProvider
	routeAgentConfig    = config.RouteAgent
	resolvedRouteConfig = config.ResolvedRoute
	routeConfigError    = config.RouteError
	agentProfile        = config.AgentProfile
	authCfg             = config.Auth
	gatewayConfig       = config.Gateway
	dashboardConfig     = config.Dashboard
	peerConfig          = config.Peer
	relayConfig         = config.Relay
	channelConfig       = config.Channel
	imessageConfig      = config.IMessage
	improveConfig       = config.Improve
	cronJobConfig       = config.CronJob
	skillConfig         = config.Skill
	providerKind        = config.ProviderKind
	credentials         = config.Credentials
	settings            = config.Settings
	execProfileSetting  = config.ExecProfile
)

const (
	defaultEmbedEndpoint = config.DefaultEmbedEndpoint
	defaultEmbedModel    = config.DefaultEmbedModel
	defaultEmbedDim      = config.DefaultEmbedDim
	defaultVLLMToolFmt   = config.DefaultVLLMToolFmt
	currentSchemaVersion = config.CurrentSchemaVersion
	defaultPlanCeiling   = config.DefaultPlanCeiling
)

var (
	providerKinds = config.ProviderKinds
	providerOrder = config.ProviderOrder
)

func configuredBudgets(lc *launchConfig) orchestra.Budgets { return config.EffectiveBudgets(lc) }

func validAutoAccept(m string) bool { return config.ValidAutoAccept(m) }

func launchConfigPath(cfgDir string) string { return config.Path(cfgDir) }

func loadLaunchConfig(cfgDir string) (*launchConfig, error) { return config.Load(cfgDir) }

func followLaunchConfig(cfgDir string) func() (*launchConfig, error) {
	var had atomic.Bool
	_, err := os.Stat(launchConfigPath(cfgDir))
	had.Store(!errors.Is(err, fs.ErrNotExist))
	return func() (*launchConfig, error) {
		lc, err := config.Read(cfgDir)
		if !errors.Is(err, fs.ErrNotExist) {
			had.Store(true)
		} else if !had.Load() {
			return &launchConfig{}, nil
		}
		return lc, err
	}
}

var persistMu sync.Mutex

func persistLaunchConfig(cfgDir string, mem *launchConfig, fn func(*launchConfig)) error {
	persistMu.Lock()
	defer persistMu.Unlock()
	err := config.Persist(cfgDir, mem, fn)
	if err != nil {
		sysNotSaved.Log(context.Background(), "what", "config.json", "path", config.Path(cfgDir), "err", err)
	}
	return err
}

func errNotSaved(what string, err error) error {
	return fmt.Errorf("%s applies now but was not saved, so a restart will undo it: %w", what, err)
}

func persistChoice(cfgDir string, lc *launchConfig, tell func(string), what string, fn func(*launchConfig)) {
	if lc == nil {
		return
	}
	if err := persistLaunchConfig(cfgDir, lc, fn); err != nil && tell != nil {
		tell(errNotSaved(what, err).Error())
	}
}

func atomicWrite(path string, data []byte) error { return config.AtomicWrite(path, data) }

func resolveRouteConfig(lc *launchConfig) (resolvedRouteConfig, error) {
	return config.ResolveRoute(lc)
}

func routeBlockPresent(lc *launchConfig) bool { return config.RouteBlockPresent(lc) }

func routeEndpointIsLoopback(endpoint string) bool {
	return config.RouteEndpointIsLoopback(endpoint)
}

func credentialsPath(cfgDir string) string { return config.CredentialsPath(cfgDir) }

func loadCredentials(cfgDir string) (*credentials, error) { return config.LoadCredentials(cfgDir) }

func peekCredentials(cfgDir string) (*credentials, error) { return config.PeekCredentials(cfgDir) }

func resolveSecret(cfgDir, providerID string, auth authCfg) string {
	return config.ResolveSecret(cfgDir, providerID, auth)
}

func resolveSecretWith(load func(string) (*credentials, error), cfgDir, providerID string, auth authCfg) string {
	return config.ResolveSecretWith(load, cfgDir, providerID, auth)
}

func settingsPath(cfgDir, agentID string) string { return config.SettingsPath(cfgDir, agentID) }

func loadSettings(cfgDir, agentID string) (*settings, error) {
	return config.LoadSettings(cfgDir, agentID)
}
