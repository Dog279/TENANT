package config

import (
	"fmt"
	"strings"
	"time"

	"tenant/internal/orchestra"
	"tenant/internal/route"
)

type Launch struct {
	SchemaVersion int `json:"schema_version,omitempty"`

	InstanceID string `json:"instance_id,omitempty"`

	Peer Peer `json:"peer,omitempty"`

	Provider           string                   `json:"provider,omitempty"`
	Providers          map[string]*Provider     `json:"providers,omitempty"`
	Embed              *Provider                `json:"embed,omitempty"`
	Route              *Route                   `json:"route,omitempty"`
	Gateway            Gateway                  `json:"gateway,omitempty"`
	Container          Container                `json:"container,omitempty"`
	Dashboard          Dashboard                `json:"dashboard,omitempty"`
	TurnScheduler      TurnScheduler            `json:"turn_scheduler,omitempty"`
	Tailscale          Tailscale                `json:"tailscale,omitempty"`
	TUI                TUI                      `json:"tui,omitzero"`
	Relay              Relay                    `json:"relay,omitempty"`
	Telegram           Channel                  `json:"telegram,omitempty"`
	Deliver            string                   `json:"deliver,omitempty"`
	IMessage           IMessage                 `json:"imessage,omitempty"`
	Fleet              Fleet                    `json:"fleet,omitzero"`
	Cron               Cron                     `json:"cron,omitempty"`
	Desktop            bool                     `json:"desktop,omitempty"`
	MCPRemotes         []string                 `json:"mcp_remotes,omitempty"`
	MCPTrust           map[string]string        `json:"mcp_trust,omitempty"`
	MCPServers         []MCPServer              `json:"mcp_servers,omitempty"`
	Improve            Improve                  `json:"improve,omitempty"`
	Skills             map[string]*Skill        `json:"skills,omitempty"`
	Agents             map[string]*AgentProfile `json:"agents,omitempty"`
	Budgets            orchestra.Budgets        `json:"budgets,omitempty"`
	PlanLoopCeiling    int                      `json:"plan_loop_ceiling,omitempty"`
	RepeatGuard        int                      `json:"repeat_guard,omitempty"`
	Judge              *Judge                   `json:"judge,omitempty"`
	LegacyJudgeLoop    *JudgeLoop               `json:"judge_loop,omitempty"`
	Fallbacks          []string                 `json:"fallbacks,omitempty"`
	HealthGating       *HealthGating            `json:"health_gating,omitempty"`
	LazyTools          *bool                    `json:"lazy_tools,omitempty"`
	ScriptTools        bool                     `json:"script_tools,omitempty"`
	PerTurnToolRanking bool                     `json:"per_turn_tool_ranking,omitempty"`
	BrowserNoSandbox   bool                     `json:"browser_no_sandbox,omitempty"`
	Goal               Goal                     `json:"goal,omitempty"`
	Logs               Logs                     `json:"logs,omitempty"`
	Runs               RunTrace                 `json:"runs,omitempty"`
	Privacy            Privacy                  `json:"privacy,omitempty"`
	UpdateCheck        *bool                    `json:"update_check,omitempty"`
	ConversationTitles *bool                    `json:"conversation_titles,omitempty"`

	Backend       string `json:"backend,omitempty"`
	VLLMEndpoint  string `json:"vllm_endpoint,omitempty"`
	VLLMModel     string `json:"vllm_model,omitempty"`
	VLLMToolFmt   string `json:"vllm_tool_format,omitempty"`
	EmbedEndpoint string `json:"embed_endpoint,omitempty"`
	EmbedModel    string `json:"embed_model,omitempty"`
	EmbedDim      int    `json:"embed_dim,omitempty"`
	SSEAddr       string `json:"sse_addr,omitempty"`
}

type Logs struct {
	Dir           string               `json:"dir,omitempty"`
	RetentionDays int                  `json:"retention_days,omitempty"`
	Level         string               `json:"level,omitempty"`
	MaxFieldBytes int                  `json:"max_field_bytes,omitempty"`
	Store         *bool                `json:"store,omitempty"`
	BudgetMB      int                  `json:"budget_mb,omitempty"`
	Diagnostic    LogLimits            `json:"diagnostic,omitzero"`
	Security      SecurityLog          `json:"security,omitzero"`
	PerLog        map[string]LogPolicy `json:"per_log,omitempty"`
	RateLimit     LogRate              `json:"rate_limit,omitzero"`
	Alerts        []AlertRule          `json:"alerts,omitempty"`
}

type AlertRule struct {
	Name      string         `json:"name"`
	Filter    string         `json:"filter,omitempty"`
	Threshold AlertThreshold `json:"threshold,omitzero"`
	Action    AlertAction    `json:"action,omitzero"`
	Throttle  string         `json:"throttle,omitempty"`
	Disabled  bool           `json:"disabled,omitempty"`
}

type AlertThreshold struct {
	Count  int    `json:"count,omitempty"`
	Window string `json:"window,omitempty"`
}

type AlertAction struct {
	Kind   string `json:"kind,omitempty"`
	Target string `json:"target,omitempty"`
}

type LogRate struct {
	PerSecond float64 `json:"per_second,omitempty"`
	Burst     int     `json:"burst,omitempty"`
}

type LogLimits struct {
	MaxMB      int `json:"max_mb,omitempty"`
	MaxAgeDays int `json:"max_age_days,omitempty"`
}

type SecurityLog struct {
	MaxMB      int    `json:"max_mb,omitempty"`
	MaxAgeDays int    `json:"max_age_days,omitempty"`
	Witness    string `json:"witness,omitempty"`
	OnFailure  string `json:"on_failure,omitempty"`
}

type LogPolicy struct {
	MaxMB      int    `json:"max_mb,omitempty"`
	MaxAgeDays int    `json:"max_age_days,omitempty"`
	MinLevel   string `json:"min_level,omitempty"`
	OnFull     string `json:"on_full,omitempty"`
}

type Privacy struct {
	RetentionDays map[string]int `json:"retention_days,omitempty"`
}

type RunTrace struct {
	MaxAgeDays       int  `json:"max_age_days,omitempty"`
	MaxCount         int  `json:"max_count,omitempty"`
	RedactToolBodies bool `json:"redact_tool_bodies,omitempty"`
}

type HealthGating struct {
	SlowThresholdMS int     `json:"slow_threshold_ms,omitempty"`
	MinSamples      int     `json:"min_samples,omitempty"`
	Alpha           float64 `json:"alpha,omitempty"`
	CooldownMS      int     `json:"cooldown_ms,omitempty"`
}

func EffectiveBudgets(lc *Launch) orchestra.Budgets {
	if lc == nil {
		return orchestra.DefaultBudgets()
	}
	return lc.Budgets.WithDefaults()
}

type Goal struct {
	LoopCeiling int `json:"loop_ceiling,omitempty"`
}

type TurnScheduler struct {
	QueueDepth   int            `json:"queue_depth,omitempty"`
	SourceQuotas map[string]int `json:"source_quotas,omitempty"`
}

type Provider struct {
	Kind                string `json:"kind"`
	Endpoint            string `json:"endpoint,omitempty"`
	Model               string `json:"model,omitempty"`
	ToolFmt             string `json:"tool_format,omitempty"`
	EmbedDim            int    `json:"embed_dim,omitempty"`
	Auth                Auth   `json:"auth,omitempty"`
	Reasoning           string `json:"reasoning,omitempty"`
	Vision              string `json:"vision,omitempty"`
	RequestTimeout      string `json:"request_timeout,omitempty"`
	MaxToolResultTokens int    `json:"max_tool_result_tokens,omitempty"`
	LazyToolsAbove      int    `json:"lazy_tools_above,omitempty"`
	SkillsInline        bool   `json:"skills_inline,omitempty"`
	ScriptTools         *bool  `json:"script_tools,omitempty"`
	Scope               string `json:"scope,omitempty"`
}

type Route struct {
	Enabled             bool                  `json:"enabled,omitempty"`
	Mode                string                `json:"mode,omitempty"`
	Assist              bool                  `json:"assist,omitempty"`
	Provider            *RouteProvider        `json:"provider,omitempty"`
	TimeoutMS           int                   `json:"timeout_ms,omitempty"`
	NeverCloud          *bool                 `json:"never_cloud,omitempty"`
	MinComplexityForBig int                   `json:"min_complexity_for_big,omitempty"`
	StickySession       *bool                 `json:"sticky_session,omitempty"`
	BigRole             string                `json:"big_role,omitempty"`
	ForceProfile        string                `json:"force_profile,omitempty"`
	Agents              map[string]RouteAgent `json:"agents,omitempty"`
	Rules               []RouteRule           `json:"rules,omitempty"`
	LogRetentionDays    int                   `json:"log_retention_days,omitempty"`
}

type RouteProvider struct {
	Endpoint string `json:"endpoint,omitempty"`
	Model    string `json:"model,omitempty"`
}

type RouteAgent struct {
	Mode       string `json:"mode,omitempty"`
	NeverCloud *bool  `json:"never_cloud,omitempty"`
}

type ResolvedRoute struct {
	Enabled             bool
	Mode                string
	Assist              bool
	Endpoint            string
	Model               string
	TimeoutMS           int
	NeverCloud          bool
	MinComplexityForBig int
	StickySession       bool
	BigRole             string
	ForceProfile        string
	Agents              map[string]RouteAgent
	Rules               route.Rules
	LogRetentionDays    int
}

type AgentProfile struct {
	Provider    string `json:"provider"`
	Model       string `json:"model,omitempty"`
	Soul        string `json:"soul,omitempty"`
	Description string `json:"description,omitempty"`
	Builtin     bool   `json:"-"`
}

type Auth struct {
	Mode   string `json:"mode,omitempty"`
	KeyEnv string `json:"key_env,omitempty"`
	Stored bool   `json:"stored,omitempty"`
}

type Container struct {
	Endpoint   string `json:"endpoint,omitempty"`
	TLSCertDir string `json:"tls_cert_dir,omitempty"`
}

type Gateway struct {
	Mode    string `json:"mode,omitempty"`
	SSEAddr string `json:"sse_addr,omitempty"`
}

type Dashboard struct {
	Enabled      *bool        `json:"enabled,omitempty"`
	Addr         string       `json:"addr,omitempty"`
	TLSCert      string       `json:"tls_cert,omitempty"`
	TLSKey       string       `json:"tls_key,omitempty"`
	Auth         string       `json:"auth,omitempty"`
	AllowedHosts []string     `json:"allowed_hosts,omitempty"`
	LAN          DashboardLAN `json:"lan,omitempty"`
}

type DashboardLAN struct {
	Enabled bool     `json:"enabled,omitempty"`
	Addr    string   `json:"addr,omitempty"`
	Allow   []string `json:"allow,omitempty"`
}

func (dc Dashboard) IsEnabled() bool {
	return dc.Enabled == nil || *dc.Enabled
}

type Tailscale struct {
	Serve bool `json:"serve,omitempty"`
}

type TUI struct {
	Feed string `json:"feed,omitempty"`
}

type Peer struct {
	Listen    string `json:"listen,omitempty"`
	Transport string `json:"transport,omitempty"`
}

type Channel struct {
	Enabled         bool              `json:"enabled,omitempty"`
	OperatorID      string            `json:"operator_id,omitempty"`
	AllowExec       bool              `json:"allow_exec,omitempty"`
	Permissions     map[string]string `json:"permissions,omitempty"`
	KnownCategories []string          `json:"known_categories,omitempty"`
	ApprovalTimeout string            `json:"approval_timeout,omitempty"`
}

type Relay struct {
	Channel
	CardStyle  string `json:"card_style,omitempty"`
	AllowFleet bool   `json:"allow_fleet,omitempty"`
}

type Fleet struct {
	Listen        string `json:"listen,omitempty"`
	RemoteConfirm bool   `json:"remote_confirm,omitempty"`
	Confirm       string `json:"confirm,omitempty"`
}

type IMessage struct {
	AllowFrom       []string          `json:"allow_from,omitempty"`
	Enabled         bool              `json:"enabled,omitempty"`
	Passive         bool              `json:"passive,omitempty"`
	Operator        string            `json:"operator,omitempty"`
	Permissions     map[string]string `json:"permissions,omitempty"`
	KnownCategories []string          `json:"known_categories,omitempty"`
	AllowFleet      bool              `json:"allow_fleet,omitempty"`
}

const ImproveAtOnceMax = 4

type Improve struct {
	Quality              *bool  `json:"quality,omitempty"`
	Improvement          *bool  `json:"improvement,omitempty"`
	AtOnce               int    `json:"at_once,omitempty"`
	TimeLimit            string `json:"time_limit,omitempty"`
	Approval             string `json:"approval,omitempty"`
	AutoAccept           string `json:"auto_accept,omitempty"`
	TrustMinAcks         int    `json:"trust_min_acks,omitempty"`
	TrustWindow          int    `json:"trust_window,omitempty"`
	EvalEvery            string `json:"eval_every,omitempty"`
	EvalAt               string `json:"eval_at,omitempty"`
	Profile              string `json:"profile,omitempty"`
	SoulNudgeEvery       string `json:"soul_nudge_every,omitempty"`
	ReflectEvery         string `json:"reflect_every,omitempty"`
	GradeEvery           string `json:"grade_every,omitempty"`
	CandidateEvery       string `json:"candidate_every,omitempty"`
	IntakeEvery          string `json:"intake_every,omitempty"`
	IntakeAccept         bool   `json:"intake_accept,omitempty"`
	IntakeMax            int    `json:"intake_max,omitempty"`
	LoopEvery            string `json:"loop_every,omitempty"`
	JobsEvery            string `json:"jobs_every,omitempty"`
	WorkChecks           bool   `json:"work_checks,omitempty"`
	QualityModel         string `json:"quality_model,omitempty"`
	QualityModelKind     string `json:"quality_model_kind,omitempty"`
	QualityModelEndpoint string `json:"quality_model_endpoint,omitempty"`
	QualityModelKeyEnv   string `json:"quality_model_key_env,omitempty"`
	LegacyJudge          string `json:"judge,omitempty"`
	LegacyJudgeKind      string `json:"judge_kind,omitempty"`
	LegacyJudgeEndpoint  string `json:"judge_endpoint,omitempty"`
	LegacyJudgeKeyEnv    string `json:"judge_key_env,omitempty"`
}

func (i Improve) QualityOn() bool { return i.Quality == nil || *i.Quality }

func (i Improve) ImprovementOn() bool { return i.Improvement == nil || *i.Improvement }

func (i Improve) RunsAtOnce() int {
	if i.AtOnce < 1 || i.AtOnce > ImproveAtOnceMax {
		return ImproveAtOnceMax
	}
	return i.AtOnce
}

func (i Improve) NightLimit() (time.Duration, error) {
	s := strings.TrimSpace(i.TimeLimit)
	if s == "" {
		return 0, nil
	}
	d, err := time.ParseDuration(s)
	if err != nil || d <= 0 {
		return 0, fmt.Errorf("improve.time_limit %q is not a length like 6h or 90m", s)
	}
	return d, nil
}

func (i Improve) KeptGoesLive() bool { return i.Approval == "" || i.Approval == "allow" }

func ValidAutoAccept(m string) bool {
	switch m {
	case "", "off", "on", "trusted":
		return true
	}
	return false
}

type Cron struct {
	Jobs          []CronJob         `json:"jobs,omitempty"`
	MachineJobs   []CronJob         `json:"machine_jobs,omitempty"`
	Timezone      string            `json:"timezone,omitempty"`
	AllowExec     bool              `json:"allow_exec,omitempty"`
	Catchup       bool              `json:"catchup,omitempty"`
	PerRunMinutes int               `json:"per_run_minutes,omitempty"`
	Defaults      CronDefaults      `json:"defaults,omitzero"`
	AgentMay      map[string]string `json:"agent_may,omitempty"`
}

type CronDefaults struct {
	Exec        bool              `json:"exec,omitempty"`
	Fleet       []string          `json:"fleet,omitempty"`
	Permissions map[string]string `json:"permissions,omitempty"`
}

type CronJob struct {
	ID          string            `json:"id"`
	Name        string            `json:"name,omitempty"`
	Spec        string            `json:"spec"`
	Prompt      string            `json:"prompt"`
	Enabled     bool              `json:"enabled"`
	Kind        string            `json:"kind,omitempty"`
	Exec        bool              `json:"exec,omitempty"`
	TZ          string            `json:"tz,omitempty"`
	Fleet       []string          `json:"fleet,omitempty"`
	UseDefault  []string          `json:"use_default,omitempty"`
	Permissions map[string]string `json:"permissions,omitempty"`
	Machine     string            `json:"machine,omitempty"`
	Improve     string            `json:"improve,omitempty"`
	Data        string            `json:"data,omitempty"`
	Outside     bool              `json:"outside,omitempty"`
}

type Skill struct {
	Enabled  bool              `json:"enabled,omitempty"`
	Settings map[string]string `json:"settings,omitempty"`
}

const (
	DefaultEmbedEndpoint            = "http://localhost:11434"
	DefaultEmbedModel               = "nomic-embed-text"
	DefaultEmbedDim                 = 768
	DefaultRouteMode                = "shadow"
	DefaultRouteTimeoutMS           = 250
	DefaultRouteModel               = route.DefaultModel
	DefaultRouteNeverCloud          = route.DefaultNeverCloud
	DefaultRouteMinComplexityForBig = route.DefaultMinComplexityForBig
	DefaultRouteStickySession       = route.DefaultStickySession
	DefaultVLLMToolFmt              = "gemma"
	CurrentSchemaVersion            = 2
)

type Judge struct {
	Enabled  bool   `json:"enabled"`
	Kind     string `json:"kind,omitempty"`
	Endpoint string `json:"endpoint,omitempty"`
	Model    string `json:"model,omitempty"`
	Rounds   int    `json:"rounds,omitempty"`
}

type JudgeLoop struct {
	Enabled   bool   `json:"enabled"`
	Endpoint  string `json:"endpoint,omitempty"`
	Model     string `json:"model,omitempty"`
	MaxRounds int    `json:"max_rounds,omitempty"`
}

const (
	JudgeDefaultRounds = 3
	JudgeMaxRounds     = 5
)

func (j *Judge) RoundsOrDefault() int {
	if j == nil || j.Rounds <= 0 {
		return JudgeDefaultRounds
	}
	return min(j.Rounds, JudgeMaxRounds)
}
