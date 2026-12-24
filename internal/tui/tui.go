package tui

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/atotto/clipboard"
	"github.com/charmbracelet/bubbles/key"
	"github.com/charmbracelet/bubbles/spinner"
	"github.com/charmbracelet/bubbles/textarea"
	"github.com/charmbracelet/bubbles/textinput"
	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"tenant/internal/agent"
	"tenant/internal/attach"
	"tenant/internal/control"
	"tenant/internal/fsperm"
	modelpkg "tenant/internal/model"
	"tenant/internal/uicomp"
)

type Config struct {
	Agent           *agent.Agent
	Attachments     *attach.Store
	Events          <-chan agent.Event
	AgentID         string
	Backend         string
	Model           string
	FeedOff         bool
	SaveFeed        func(on bool) error
	System          <-chan string
	SavePath        string
	RefuseAttach    func(path string) error
	Tools           ToolControl
	Skills          SkillControl
	SkillConfig     SkillConfigControl
	SkillSeeds      func(bundle string) (int, error)
	Memory          MemoryControl
	Approvals       <-chan ApprovalRequest
	ResolveApproval func(id string, d ApprovalDecision) bool
	Perms           PermissionControl
	Dash            DashboardControl
	Tailscale       TailscaleControl
	Quality         QualityModelControl
	Judge           JudgeControl
	Relay           RelayControl
	Telegram        RelayControl
	Deliver         DeliverControl
	IMessage        IMessageControl
	Cron            CronControl
	Desktop         DesktopControl
	Logs            control.LogsControl
	MCP             MCPControl
	Peer            PeerControl
	Fleet           FleetControl

	GitHub    GitHubControl
	Secrets   SecretsControl
	Setup     SetupControl
	Feedback  FeedbackControl
	Eval      EvalControl
	Models    ModelControl
	Route     RouteControl
	Research  ResearchControl
	Reconnect ReconnectControl

	Agents AgentControl

	Goals      GoalControl
	Review     ReviewControl
	TeamEvents <-chan TeamEvent

	RecordUsage func(in, out int, traceID string)

	ResearchTimeline <-chan ResearchTimelineUpdate
}

type TeamEvent struct {
	AgentID string
	Event   agent.Event
}

type MemoryControl interface {
	Stats() string
	Search(query string) string
	Facts(query string) string
	Recent(n int) string
	Forget(target string) string
	SoulView() string
	SoulImport(path string) string
	RulesView() string
	Distill() string
	ProfileView() string
	ProfileRefresh() string
}

type SkillInfo struct {
	Name        string
	Description string
	Enabled     bool
	Status      string
	Trusted     bool
	Origin      string
}

type SkillDetail struct {
	Name, Description, Recipe, Status string
	Enabled, Trusted                  bool
	Origin, Version                   string
	RequiresTools                     []string
	NotOffered                        string

	Source, Digest, License, Compatibility string
	Scripts                                []string
	ScriptsDir                             string
	Files                                  []string
	ImportedAt                             time.Time
}

type SkillControl interface {
	SkillList() []SkillInfo
	AddSkill(name, description, recipe string) error
	SetSkillEnabled(name string, on bool) (bool, error)
	ForgetSkill(name string) (bool, error)
	AcceptSkill(name string) (bool, error)

	SkillHistory(name string) ([]SkillHistoryEntry, error)
	SkillCurrent(name string) (*SkillSnapshot, error)
	SkillRevert(name string, version int) error

	AutoAcceptMode() string
	SetAutoAccept(mode string) error

	ImportSkill(path string, trust bool) (string, error)
	ExportSkill(name, dir string) (string, error)
	SetSkillTrust(name string, trusted bool) (bool, error)
	SkillDetail(name string) (*SkillDetail, error)
}

type FeedbackControl interface {
	Ack() (status string, err error)
	Undo() (status string, err error)
}

type EvalControl interface {
	Status() string
	SetEvery(spec string) (string, error)
	SetAt(spec string) (string, error)
	Off() (string, error)
	RunNow() (string, error)
	Trend(n int) string
	Diff() (string, error)
}

type SkillHistoryEntry struct {
	Version          int
	PriorDescription string
	PriorRecipe      string
	PriorStatus      string
	ChangeSource     string
	ChangedAt        time.Time
}

type SkillSnapshot struct {
	Name        string
	Description string
	Recipe      string
	Status      string
}

type ToolInfo = control.ToolInfo

type SkillConfigInfo struct {
	ID         string
	Label      string
	Configured bool
	Enabled    bool
	Legacy     bool
	SetupHint  string
}

type SkillConfigControl interface {
	SkillList() []SkillConfigInfo
	SkillShow(id string) (string, error)
	SkillConfigure(args []string, noEnable bool) (string, error)
	SkillProbe(id string) (string, error)
	SkillClear(id, field string) (string, error)
	SkillFields(id string) ([]SkillField, error)
}

type SkillField struct {
	Key          string
	Prompt       string
	Secret       bool
	Required     bool
	Default      string
	Options      []string
	OptionLabels []string
	ShowIf       func(values map[string]string) bool
	NoteAfter    func(value string) (msg string, abort bool)
}

type ToolControl interface {
	ToolList() []ToolInfo
	SetEnabled(target string, on bool) (int, string, error)
	SetPluginEnabled(label string, on bool) (int, string, error)
	Plugins() []string
}

type toolRankingReporter interface {
	RankingStatus() (ranked bool, surfaced, catalog int, reason string, ok bool)
}

type ApprovalDecision = control.ApprovalDecision

const (
	DenyOnce       = control.DenyOnce
	ApproveOnce    = control.ApproveOnce
	ApproveSession = control.ApproveSession
	ApproveAlways  = control.ApproveAlways
)

type ApprovalRequest = control.ApprovalRequest

type ToolRuleInfo = control.ToolRuleInfo

type ToolRuleControl interface {
	Rules() []ToolRuleInfo
	SetRule(pattern, mode string) error
	RemoveRule(pattern string) (bool, error)
}

type PermissionInfo = control.PermissionInfo

type PermissionControl interface {
	Permissions() []PermissionInfo
	SetPermission(category, mode string) (bool, error)
}

type DashboardControl interface {
	Enable() (addr string, err error)
	Disable() error
	Status() (running bool, addr string)
}

type DashboardLANControl interface {
	ServeLAN(addr string) (string, error)
	StopLAN() (string, error)
	LANStatus() string
}

type TailscaleControl interface {
	Status() (TailscaleStatus, error)
	Serve() (url string, err error)
	Unserve() error
}

type JudgeControl interface {
	Status() string
	On() (bool, string)
	Set(on bool) (string, error)
	Use(kind, endpoint, model string) (string, error)
	Setup(kind, endpoint, key, model string) (string, error)
	Rounds(n int) (string, error)
	Saved() (endpoint string, hasKey bool)
}

type QualityModelControl interface {
	Current() string
	Set(kind, model, endpoint string) (msg string, err error)
	Clear() error
}

type TailscaleStatus struct {
	Installed bool
	LoggedIn  bool
	State     string
	DNSName   string
	Serving   bool
	URL       string
	Detail    string
}

type RelayControl interface {
	Enable() error
	Disable() error
	Status() (running bool, operatorSet bool, execOn bool)
	SetOperator(id string) error
	SetExec(on bool) error
	Perms() PermissionControl
	SetApprovalTimeout(d time.Duration) error
	ApprovalTimeout() time.Duration
}

type DeliverControl interface {
	Deliver() string
	SetDeliver(target string) error
	DeliverTargets() []string
}

type IMessageControl interface {
	AllowList() []string
	Allow(handle string) (normalized string, added bool, err error)
	Deny(handle string) (normalized string, removed bool, err error)
	Clear() (n int, err error)
	ResponderOn() bool
	SetResponder(on bool) (status string, err error)
	Passive() bool
	SetPassive(on bool) (status string, err error)
	Perms() PermissionControl
}

type CronControl interface {
	Jobs() []CronJobView
	Add(spec CronAddSpec) (CronJobView, error)
	Remove(id string) (removed bool, err error)
	SetEnabled(id string, on bool) (view CronJobView, changed bool, err error)
	RunNow(id string) error
	ExecEnabled() bool
	SetExec(on bool) error
}

type MCPControl interface {
	List() []MCPServerInfo
	Add(url string) (MCPServerInfo, error)
	Remove(target string) (removed bool, err error)
	SetTrust(target, mode string) (MCPServerInfo, error)
	Confirm(target string, tools []string) (label string, confirmed []string, err error)
}

type MCPServerInfo struct {
	Label       string
	URL         string
	Enabled     bool
	ToolCount   int
	Trust       string
	NeedsReauth bool
	AuthErr     string
	AuthSince   time.Time
	Held        []string
	HeldUnasked []string
	HeldDetail  map[string]string
	HeldMarks   map[string]string
}

type GitHubRepoInfo struct {
	Slug    string
	Write   bool
	Primary bool
}

type GitHubControl interface {
	Repos() ([]GitHubRepoInfo, error)
	SetWrite(repo string, write bool) (GitHubRepoInfo, error)
	Add(repo string, write bool) (GitHubRepoInfo, error)
	Remove(repo string) (bool, error)
}

type PeerControl interface {
	List() []PeerInfo
	Show(name string) (PeerInfo, bool)
	Remove(name string) (bool, error)
	SetShare(name, capability string, allow bool) (PeerInfo, error)
	Rename(old, newName string) error
	Invite(label, url string) (pin string, run func(context.Context) (string, error), err error)
	Serve(addr string) (boundAddr string, err error)
	Reconnect() (int, error)
	Stats() []PeerFedStat
	Health() []PeerHealth
}

type PeerHealth struct {
	Name            string
	State           string
	Detail          string
	LastSeenUnix    int64
	TheirShare      []string
	TheirShareKnown bool
}

type PeerFedStat struct {
	Peer    string
	Queries int
	Hits    int
	Denied  int
	Errors  int
	Empty   int
	Bytes   int64
}

var PeerShareCaps = []string{"wiki", "memory", "skills", "exec", "llm"}

type PeerInfo struct {
	Name       string
	InstanceID string
	URL        string
	Dial       bool
	TokenState string
	Share      map[string]bool
}

type CronAddSpec struct {
	Name    string
	Spec    string
	Prompt  string
	Kind    string
	Exec    bool
	TZ      string
	Machine string
}

type CronJobView struct {
	ID         string
	Name       string
	Spec       string
	Prompt     string
	Enabled    bool
	Kind       string
	Exec       bool
	TZ         string
	NextRun    string
	LastRun    string
	LastStatus string
	Fleet      []string
	Machine    string
	State      string
	Note       string
}

type SecretsControl interface {
	List() []SecretItem
	Set(credID, value string) error
	Remove(credID string) error
}

type SecretItem struct {
	CredID   string
	Name     string
	Category string
	Set      bool
}

func renderExpansion(exp *agent.CompactionExpansion) string {
	const maxShow, clip = 30, 300
	var b strings.Builder
	rng := "full session"
	if !exp.Source.After.IsZero() || !exp.Source.Before.IsZero() {
		rng = exp.Source.After.Format("2006-01-02 15:04") + " – " + exp.Source.Before.Format("2006-01-02 15:04")
	}
	origin := exp.Source.Origin
	if origin == "" {
		origin = "working"
	}
	fmt.Fprintf(&b, "compaction provenance — %d turns from %s (source: %s)", exp.Source.MsgCount, rng, origin)
	if len(exp.Events) == 0 {
		b.WriteString("\n(no archived turns found for this span)")
		return b.String()
	}
	shown := exp.Events
	truncated := false
	if len(shown) > maxShow {
		shown = shown[len(shown)-maxShow:]
		truncated = true
	}
	for _, ev := range shown {
		content := strings.TrimSpace(ev.Content)
		if len([]rune(content)) > clip {
			content = string([]rune(content)[:clip]) + "…"
		}
		fmt.Fprintf(&b, "\n[%s] %s", ev.Role, content)
	}
	if truncated {
		fmt.Fprintf(&b, "\n\n(showing the last %d of %d turns — full audit at /memory/provenance in the dashboard)", maxShow, len(exp.Events))
	}
	return b.String()
}

func parseOnOff(s string) (on bool, ok bool) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "on", "enable", "yes", "true", "1":
		return true, true
	case "off", "disable", "no", "false", "0":
		return false, true
	}
	return false, false
}

type ModelInfo struct {
	Name     string
	Kind     string
	Endpoint string
	Model    string
	Active   bool
	Degraded bool
}

type ModelControl interface {
	ModelList() []ModelInfo
	UseModel(name, modelOverride string) (status, activeModel string, err error)
	ListProviderModels(name string) (models []string, err error)
	AddModel(name, endpoint, toolFormat string) (string, error)
	AddCloudModel(kind, apiKey string) (string, error)
	RemoveModel(name string) (string, error)
	ReloadKeys() (status string, err error)
	LoopCeiling() int
	SetLoopCeiling(n int) (string, error)
	RepeatGuard() int
	SetRepeatGuard(n int) (string, error)
	Vision() string
	SetVision(v string) (string, error)
	ReasoningSupported() bool
	ReasoningEffort() string
	ReasoningLevels() []string
	SetReasoningEffort(effort string) (status string, err error)
	Fallback() []string
	HealthGating() string
	SetFallback(names []string) (status string, err error)
}

type RouteControl interface {
	Status(ctx context.Context) string
	Why(n int) string
	Stats() string
	SetMode(mode string) (string, error)
	Force(profileID string) (string, error)
	ConfigureInfo() (RouteConfigureInfo, error)
	SetBig(provider, model string) (string, error)
	SetPolicy(field, value string) (string, error)
}

type ResearchControl interface {
	Research(ctx context.Context, question string) (report string, err error)

	ResearchAfterClarify(ctx context.Context, enrichedQuestion string) (report string, err error)

	ResearchHistory(limit int) ([]ResearchHistoryRow, error)
	ResearchShow(id string) (string, error)
	ResearchReplay(ctx context.Context, id string) (report string, err error)
	ResearchDelete(id string) error
}

type ResearchClarifyError interface {
	error
	ClarifyQuestions() []string
	ClarifyOriginal() string
}

type ResearchHistoryRow struct {
	ID       string
	Question string
	Status   string
	Started  time.Time
	Duration time.Duration
	Model    string
	Cycles   int
	NumFinds int
	NumRefs  int
	ReplayOf string
}

type ResearchPhase string

const (
	ResearchPhasePlanning  ResearchPhase = "planning"
	ResearchPhaseDispatch  ResearchPhase = "dispatched"
	ResearchPhaseReflect   ResearchPhase = "reflecting"
	ResearchPhaseSynth     ResearchPhase = "synthesizing"
	ResearchPhaseDone      ResearchPhase = "done"
	ResearchPhaseError     ResearchPhase = "error"
	ResearchPhaseClarify   ResearchPhase = "clarify"
	ResearchPhaseInterrupt ResearchPhase = "interrupted"
)

type ResearchAgentRow struct {
	ID        string
	SubQ      string
	Status    string
	NumTools  int
	NumOK     int
	NumErr    int
	ResultLen int
}

type ResearchTimelineUpdate struct {
	Kind  string
	Cycle int
	Total int

	Started *ResearchStartedData
	Plan    *ResearchPlanData
	Wave    *ResearchWaveData
	Agent   *ResearchAgentRow
	Reflect *ResearchReflectData
	Synth   *ResearchSynthData
	Done    *ResearchDoneData
}

type ResearchStartedData struct {
	Question string
}

type ResearchPlanData struct {
	SubQuestions []string
}

type ResearchWaveData struct {
	From, To, Total int
}

type ResearchReflectData struct {
	Gaps []string
}

type ResearchSynthData struct {
	Starting bool
}

type ResearchDoneData struct {
	Status   string
	Error    string
	NumRefs  int
	NumFinds int
	Duration time.Duration
}

type GoalControl interface {
	Set(ctx context.Context, condition string) (firstPrompt, status string, err error)
	Judge(ctx context.Context, lastResponse string) (met bool, reason string, atCap bool, err error)
	Continue(reason string) (prompt string)
	Show() GoalStatus
	Active() bool
	Clear() string
	LoopCeiling() int
}

type ReviewControl interface {
	Review(ctx context.Context, planPath string, roles []string) (report string, err error)
}

type GoalStatus struct {
	Active          bool
	Condition       string
	Turns           int
	MaxTurns        int
	LastJudge       string
	LastEval        time.Time
	Started         time.Time
	ElapsedFmt      string
	Met             bool
	GoalLoopCeiling int
}

type AgentControl interface {
	List() ([]AgentInfo, error)
	Add(name, provider, model, description, soul string) (status string, err error)
	SetModel(name, provider, model string) (status string, err error)
	Rename(oldName, newName string) (status string, err error)
	SetSoul(name, soul string) (status string, err error)
	Remove(name string) (status string, err error)
	Show(name string) (AgentDetail, error)
	Limits() ([]LimitRow, error)
}

type LimitRow struct{ Name, Key, Value, Note string }

type AgentInfo struct {
	Name        string
	Provider    string
	Model       string
	Description string
	HasSoul     bool
	Builtin     bool
	Valid       bool
}

type AgentDetail struct {
	Name        string
	Provider    string
	Model       string
	Description string
	Soul        string
}

type ReconnectControl interface {
	OnGenerationDown()
}

func Run(ctx context.Context, cfg Config) error {
	p := tea.NewProgram(newModel(ctx, cfg), tea.WithAltScreen(), tea.WithMouseCellMotion())
	_, err := p.Run()
	return err
}

type eventMsg agent.Event
type sysMsg string
type teamEvtMsg TeamEvent
type researchTimelineMsg ResearchTimelineUpdate
type approvalMsg ApprovalRequest

type goalJudgeMsg struct {
	met    bool
	reason string
	atCap  bool
	err    error
}
type compactDoneMsg struct {
	before, after int
	err           error
}
type expandDoneMsg struct {
	exp *agent.CompactionExpansion
	err error
}
type turnDoneMsg struct {
	res *agent.TurnResult
	err error
}
type researchDoneMsg struct {
	report string
	err    error
}

type sysChatMsg struct {
	text string
}

func safeErr(err error) string {
	if err == nil {
		return "(none)"
	}
	return err.Error()
}

type chatMsg struct {
	role            string
	content         string
	rendered        string
	at              time.Time
	model           string
	via             string
	tools           []toolRow
	final           bool
	cache, cacheKey string
	iter            int
}

type toolRow struct {
	id, name, args, result string
	at                     time.Time
	dur                    time.Duration
	done, isErr            bool
	pos                    int
}

type model struct {
	ctx        context.Context
	cfg        Config
	typed      bool
	setupTyped bool

	chat  viewport.Model
	feed  viewport.Model
	ta    textarea.Model
	input textinput.Model
	spin  spinner.Model

	history    []string
	histIdx    int
	histDraft  string
	mouseOn    bool
	selectMode bool

	msgs             []chatMsg
	feedLines        []string
	streaming        bool
	assistantSealed  bool
	busy             bool
	budgetPct        int
	attachments      []modelpkg.Image
	budgetUsed       int
	budgetCap        int
	sessionTok       int
	sessionTokIn     int
	sessionTokOut    int
	teamTok          int
	reqStart         time.Time
	thinkSince       time.Time
	toolsSince       time.Time
	lastTool         string
	width            int
	height           int
	ready            bool
	err              string
	chatFollow       bool
	feedFollow       bool
	toolsOpen        bool
	comp             *componentPrompt
	feedOff          bool
	inTurn           bool
	pending          []ApprovalRequest
	turnCancel       context.CancelFunc
	interrupted      bool
	pendingClarify   *pendingClarifyState
	configureSession *configureSessionState
	secretEntry      *secretEntryState
	setupEntry       *setupEntryState
	picker           *listPicker
	logs             *logsPane
	researchTimeline *researchTimelineState
}

type pendingClarifyState struct {
	Original  string
	Questions []string
}

type researchTimelineState struct {
	Question        string
	Phase           ResearchPhase
	StartedAt       time.Time
	Cycle           int
	Total           int
	Plan            []string
	Agents          []*ResearchAgentRow
	agentByID       map[string]*ResearchAgentRow
	WaveStatus      string
	LastReflectGaps []string
	DoneStatus      string
	DoneError       string
	DoneRefs        int
	DoneFinds       int
	DoneDuration    time.Duration
}

func newModel(ctx context.Context, cfg Config) *model {
	ta := textarea.New()
	ta.Placeholder = "Message the agent…"
	ta.Prompt = "┃ "
	ta.ShowLineNumbers = false
	ta.SetHeight(3)
	ta.CharLimit = inputCharLimit
	ta.Focus()
	ta.FocusedStyle.Base = lipgloss.NewStyle()
	ta.FocusedStyle.CursorLine = lipgloss.NewStyle()
	ta.FocusedStyle.Placeholder = lipgloss.NewStyle().Foreground(lipgloss.Color("240"))
	ta.FocusedStyle.Prompt = lipgloss.NewStyle().Foreground(lipgloss.Color("240"))
	ta.FocusedStyle.Text = lipgloss.NewStyle().Foreground(lipgloss.Color("15"))
	ta.KeyMap.InsertNewline = key.NewBinding(
		key.WithKeys("shift+enter", "ctrl+enter"),
		key.WithHelp("shift+enter", "newline"),
	)
	ti := textinput.New()
	ti.CharLimit = 8000
	sp := spinner.New()
	sp.Spinner = spinner.Dot
	return &model{
		ctx:        agent.ByOperator(ctx),
		cfg:        cfg,
		ta:         ta,
		input:      ti,
		spin:       sp,
		chatFollow: true,
		feedFollow: true,
		mouseOn:    true,
		feedOff:    cfg.FeedOff,
		msgs:       []chatMsg{intro(cfg)},
	}
}

func intro(cfg Config) chatMsg {
	s := fmt.Sprintf("tenant — backend=%s model=%s agent=%s · type /help for commands, watch the feed on the right.",
		cfg.Backend, cfg.Model, cfg.AgentID)
	return chatMsg{role: "system", content: s, rendered: cDim.Render(s)}
}

func (m *model) Init() tea.Cmd {
	cmds := []tea.Cmd{m.spin.Tick, m.listen()}
	if m.cfg.System != nil {
		cmds = append(cmds, m.listenSystem())
	}
	if m.cfg.Approvals != nil {
		cmds = append(cmds, m.listenApprovals())
	}
	if m.cfg.TeamEvents != nil {
		cmds = append(cmds, m.listenTeam())
	}
	if m.cfg.ResearchTimeline != nil {
		cmds = append(cmds, m.listenResearchTimeline())
	}
	return tea.Batch(cmds...)
}

func (m *model) listenTeam() tea.Cmd {
	return func() tea.Msg {
		te, ok := <-m.cfg.TeamEvents
		if !ok {
			return nil
		}
		return teamEvtMsg(te)
	}
}

func (m *model) listenResearchTimeline() tea.Cmd {
	return func() tea.Msg {
		u, ok := <-m.cfg.ResearchTimeline
		if !ok {
			return nil
		}
		return researchTimelineMsg(u)
	}
}

func (m *model) listen() tea.Cmd {
	return func() tea.Msg {
		e, ok := <-m.cfg.Events
		if !ok {
			return nil
		}
		return eventMsg(e)
	}
}

func (m *model) listenSystem() tea.Cmd {
	return func() tea.Msg {
		s, ok := <-m.cfg.System
		if !ok {
			return nil
		}
		return sysMsg(s)
	}
}

func (m *model) listenApprovals() tea.Cmd {
	return func() tea.Msg {
		r, ok := <-m.cfg.Approvals
		if !ok {
			return nil
		}
		return approvalMsg(r)
	}
}

func (m *model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	var cmds []tea.Cmd
	if start, ok := msg.(pickerStartMsg); ok {
		m.picker = start.picker
		return m, nil
	}
	if w, ok := msg.(routeWizardMsg); ok {
		if w.text != "" {
			m.sysChat(w.text)
		}
		if w.next != nil {
			if m.picker != nil {
				m.sysChat("route configure: another picker opened meanwhile — wizard stopped (settings already applied are kept); re-run /route configure to continue")
			} else {
				m.picker = w.next
			}
		}
		return m, nil
	}
	if sc, ok := msg.(sysChatMsg); ok {
		m.sysChat(sc.text)
		return m, nil
	}
	if in, ok := msg.(fleetInitMsg); ok {
		return m, in.next()
	}
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.resize(msg.Width, msg.Height)
		m.ready = true
	case tea.KeyMsg:
		if m.picker != nil {
			if cmd := m.handlePickerKey(msg); cmd != nil {
				cmds = append(cmds, cmd)
			}
			return m, tea.Batch(cmds...)
		}
		if m.logs != nil {
			return m, m.logsKey(msg)
		}
		if m.inChatInput() {
			if isImagePasteKey(msg.String()) {
				return m, m.pasteImageCmd()
			}
			if msg.Type == tea.KeyBackspace && m.deletePlaceholder() {
				return m, nil
			}
			if msg.Paste {
				if len(msg.Runes) == 0 {
					return m, m.pasteImageCmd()
				}
				if paths := pastedImagePaths(string(msg.Runes)); len(paths) > 0 {
					return m, m.attachFilesCmd(paths)
				}
				if name := string(msg.Runes); isFinderImageName(name) {
					return m, m.finderPasteCmd(name)
				}
			}
		}
		switch msg.String() {
		case "ctrl+s":
			if m.selectMode {
				m.selectMode = false
				m.sysChat("✂ select mode OFF — mouse back to the TUI (wheel scrolls panes)")
				if m.mouseOn {
					cmds = append(cmds, tea.Cmd(tea.EnableMouseCellMotion))
				}
			} else {
				m.selectMode = true
				m.sysChat("✂ SELECT MODE — drag to highlight, ⌘C to copy. Ctrl+S or Esc to return. (wheel scrolls the terminal while active)")
				cmds = append(cmds, tea.Cmd(tea.DisableMouse))
			}
			return m, tea.Batch(cmds...)
		case "ctrl+c", "esc":
			if m.secretEntry != nil {
				m.clearSecretEntry()
				m.sysChat("configuration cancelled")
				break
			}
			if m.setupEntry != nil {
				m.clearSetupEntry()
				m.sysChat("setup cancelled")
				break
			}
			if m.configureSession != nil {
				m.configureSession = nil
				m.input.Blur()
				m.input.Reset()
				m.ta.Focus()
				m.sysChat("configuration cancelled")
				break
			}
			if m.selectMode {
				m.selectMode = false
				m.sysChat("✂ select mode OFF — mouse back to the TUI")
				if m.mouseOn {
					cmds = append(cmds, tea.Cmd(tea.EnableMouseCellMotion))
				}
				break
			}
			if m.busy {
				m.interrupt()
			} else {
				m.sysChat("type /exit to quit (Ctrl-C and Esc won't close the app)")
			}
		case "ctrl+y":
			m.copyTranscript()
		case "ctrl+o":
			m.toolsOpen = !m.toolsOpen
			m.refresh()
		case "alt+f":
			m.setFeed(m.feedOff, true)
		case "enter":
			var q string
			if m.secretEntry != nil || m.setupEntry != nil || m.configureSession != nil {
				q = strings.TrimSpace(m.input.Value())
			} else {
				q = strings.TrimSpace(m.ta.Value())
			}
			switch {
			case m.busy && q != "" && !strings.HasPrefix(q, "/"):
				m.interject(q)
			case !m.busy || strings.HasPrefix(q, "/"):
				m.typed = true
				cmd := m.submit()
				m.typed = false
				if cmd != nil {
					cmds = append(cmds, cmd)
				}
			}
		case "up":
			if m.inChatInput() && m.ta.Line() == 0 && m.historyPrev() {
				m.refresh()
				return m, tea.Batch(cmds...)
			}
		case "down":
			if m.inChatInput() && m.ta.Line() == m.ta.LineCount()-1 && m.historyNext() {
				m.refresh()
				return m, tea.Batch(cmds...)
			}
		case "pgup":
			m.scrollChat(-m.pageStep())
		case "pgdown":
			m.scrollChat(m.pageStep())
		case "shift+up":
			m.scrollChat(-1)
		case "shift+down":
			m.scrollChat(1)
		case "alt+up":
			m.scrollFeed(-1)
		case "alt+down":
			m.scrollFeed(1)
		case "alt+pgup", "ctrl+pgup":
			m.scrollFeed(-m.pageStep())
		case "alt+pgdown", "ctrl+pgdown":
			m.scrollFeed(m.pageStep())
		}
	case tea.MouseMsg:
		if msg.Button == tea.MouseButtonWheelUp || msg.Button == tea.MouseButtonWheelDown {
			const step = 3
			up := msg.Button == tea.MouseButtonWheelUp
			if m.logs != nil && msg.X < m.chat.Width {
				m.logsWheel(up)
			} else if msg.X < m.chat.Width {
				if up {
					m.chat.ScrollUp(step)
				} else {
					m.chat.ScrollDown(step)
				}
				m.chatFollow = m.chat.AtBottom()
			} else {
				if up {
					m.feed.ScrollUp(step)
				} else {
					m.feed.ScrollDown(step)
				}
				m.feedFollow = m.feed.AtBottom()
			}
		}
	case imagesAttachedMsg:
		if msg.text != "" {
			m.ta.InsertString(msg.text)
		}
		m.addAttachments(msg.imgs)
		for _, n := range msg.notes {
			m.sysChat(n)
		}
		m.refresh()
		return m, msg.then
	case logsMsg:
		cmds = append(cmds, msg.apply(m))
	case eventMsg:
		m.applyEvent(agent.Event(msg))
		cmds = append(cmds, m.listen())
	case sysMsg:
		m.appendFeed(cSys.Render("⚙ " + termText(string(msg))))
		cmds = append(cmds, m.listenSystem())
	case teamEvtMsg:
		m.applyTeamEvent(TeamEvent(msg))
		cmds = append(cmds, m.listenTeam())
	case researchTimelineMsg:
		m.applyResearchTimeline(ResearchTimelineUpdate(msg))
		cmds = append(cmds, m.listenResearchTimeline())
	case approvalMsg:
		r := safeApproval(ApprovalRequest(msg))
		if !m.hasPending(r.ID) {
			m.pending = append(m.pending, r)
			m.showApproval(r)
			m.appendFeed(cErr.Render("⚠ approval needed: " + r.Category))
		}
		cmds = append(cmds, m.listenApprovals())
	case compactDoneMsg:
		switch {
		case msg.err != nil:
			m.sysChat("compaction failed: " + msg.err.Error())
		case msg.before == msg.after:
			m.sysChat("nothing to compact yet (conversation is still short)")
		default:
			m.sysChat(fmt.Sprintf("compacted context: %d → %d messages", msg.before, msg.after))
		}
	case expandDoneMsg:
		switch {
		case msg.err != nil:
			m.sysChat("expand failed: " + msg.err.Error())
		case msg.exp == nil:
			m.sysChat("nothing has been compacted yet — no summary to expand")
		default:
			m.sysChat(renderExpansion(msg.exp))
		}
	case turnDoneMsg:
		m.busy = false
		m.sealStreaming()
		m.inTurn = false
		m.thinkSince, m.toolsSince = time.Time{}, time.Time{}
		m.assistantSealed = true
		if m.turnCancel != nil {
			m.turnCancel()
			m.turnCancel = nil
		}
		if !m.interrupted && msg.err == nil {
			m.armComponent()
		}
		switch {
		case m.interrupted:
			m.sysChatStyled("⏹ interrupted — agent stopped.",
				cSys.Render("⏹ interrupted — agent stopped. Ask me something else."))
			m.appendFeed(cSys.Render("⏹ interrupted"))
		case errors.Is(msg.err, modelpkg.ErrEndpointDown):
			m.appendFeed(cErr.Render("✗ generation endpoint unreachable"))
			m.sysChat("generation endpoint unreachable — auto-reconnecting (watch the activity feed). Resend once it's back.")
			if m.cfg.Reconnect != nil {
				m.cfg.Reconnect.OnGenerationDown()
			}
		case msg.err != nil:
			m.appendFeed(cErr.Render("✗ turn error: " + clip(msg.err.Error(), 80)))
		default:
			if msg.res != nil {
				m.finalizeAssistant(msg.res.Response)
			}
			if m.cfg.Goals != nil && m.cfg.Goals.Active() && m.pendingClarify == nil &&
				m.researchTimeline == nil {
				resp := ""
				if msg.res != nil {
					resp = msg.res.Response
				}
				gc := m.cfg.Goals
				ctx := m.ctx
				cmds = append(cmds, func() tea.Msg {
					met, reason, atCap, err := gc.Judge(ctx, resp)
					return goalJudgeMsg{met: met, reason: reason, atCap: atCap, err: err}
				})
			}
		}
		if m.interrupted && m.cfg.Goals != nil && m.cfg.Goals.Active() {
			status := m.cfg.Goals.Clear()
			m.appendFeed(cSys.Render("🎯 " + status + " (interrupted)"))
		}
		m.interrupted = false
	case researchDoneMsg:
		m.busy = false
		if m.turnCancel != nil {
			m.turnCancel()
			m.turnCancel = nil
		}
		interrupted := m.interrupted
		m.interrupted = false
		switch {
		case interrupted:
			m.appendFeed(cSys.Render("⏹ research interrupted"))
			m.sysChat("⏹ research interrupted")
		case msg.err != nil:
			var clar ResearchClarifyError
			if errors.As(msg.err, &clar) {
				qs := clar.ClarifyQuestions()
				m.pendingClarify = &pendingClarifyState{
					Original:  clar.ClarifyOriginal(),
					Questions: qs,
				}
				var b strings.Builder
				b.WriteString("🤔 This question is a bit vague — quick clarification:\n")
				for i, q := range qs {
					fmt.Fprintf(&b, "  %d. %s\n", i+1, q)
				}
				b.WriteString("\nReply with your answer and I'll proceed. ")
				b.WriteString("Type /research! <q> to skip clarification for any query, or /cancel-clarify to drop this prompt.")
				m.msgs = append(m.msgs, chatMsg{role: "assistant", content: b.String()})
				m.appendFeed(cSys.Render("⏸ research paused — waiting for clarification"))
			} else {
				m.appendFeed(cErr.Render("✗ research failed: " + clip(msg.err.Error(), 80)))
				m.sysChat("research failed: " + msg.err.Error())
			}
		default:
			m.appendFeed(cOK.Render("✦ research report ready"))
			m.msgs = append(m.msgs, chatMsg{role: "assistant", content: msg.report})
		}
		var clar ResearchClarifyError
		if msg.err == nil || !errors.As(msg.err, &clar) {
			m.researchTimeline = nil
		}
	case goalJudgeMsg:
		gc := m.cfg.Goals
		switch {
		case msg.err != nil:
			m.sysChat("🎯 goal judge failed: " + clip(msg.err.Error(), 100) + " — stopping the loop")
			if gc != nil {
				_ = gc.Clear()
			}
		case msg.met:
			m.appendFeed(cOK.Render("🎯 ✦ goal met"))
			m.sysChat("🎯 ✦ goal met — autonomous loop complete.")
			if gc != nil {
				_ = gc.Clear()
			}
		case msg.atCap:
			m.appendFeed(cSys.Render("🎯 ⚠ goal hit turn cap"))
			m.sysChat("🎯 ⚠ goal hit the turn cap — stopping. Last judge: " + clip(msg.reason, 200))
			if gc != nil {
				_ = gc.Clear()
			}
		default:
			if gc == nil {
				break
			}
			prompt := gc.Continue(msg.reason)
			m.ta.SetValue(prompt)
			if subCmd := m.submit(); subCmd != nil {
				cmds = append(cmds, subCmd)
			}
		}
	case spinner.TickMsg:
		var cmd tea.Cmd
		m.spin, cmd = m.spin.Update(msg)
		cmds = append(cmds, cmd)
		if m.busy && m.streaming {
			m.refresh()
		}
	}

	var icmd tea.Cmd
	if m.secretEntry != nil || m.setupEntry != nil || m.configureSession != nil {
		if !m.input.Focused() {
			m.ta.Blur()
			m.input.Focus()
		}
		m.input, icmd = m.input.Update(msg)
	} else {
		m.ta, icmd = m.ta.Update(msg)
	}
	cmds = append(cmds, icmd)
	m.refresh()
	return m, tea.Batch(cmds...)
}

func (m *model) inChatInput() bool {
	return m.secretEntry == nil && m.setupEntry == nil && m.configureSession == nil
}

func (m *model) pushHistory(s string) {
	s = strings.TrimSpace(s)
	if s != "" {
		if n := len(m.history); n == 0 || m.history[n-1] != s {
			m.history = append(m.history, s)
		}
	}
	m.histIdx = len(m.history)
	m.histDraft = ""
}

func (m *model) historyPrev() bool {
	if len(m.history) == 0 || m.histIdx == 0 {
		return false
	}
	if m.histIdx >= len(m.history) {
		m.histDraft = m.ta.Value()
	}
	m.histIdx--
	m.setInputValue(m.history[m.histIdx])
	return true
}

func (m *model) historyNext() bool {
	if m.histIdx >= len(m.history) {
		return false
	}
	m.histIdx++
	if m.histIdx == len(m.history) {
		m.setInputValue(m.histDraft)
	} else {
		m.setInputValue(m.history[m.histIdx])
	}
	return true
}

func (m *model) setInputValue(s string) {
	m.ta.SetValue(s)
	m.ta.CursorEnd()
}

func (m *model) submit() tea.Cmd {
	var q string
	if m.secretEntry != nil || m.setupEntry != nil || m.configureSession != nil {
		q = strings.TrimSpace(m.input.Value())
	} else {
		q = strings.TrimSpace(m.ta.Value())
		m.pushHistory(q)
	}
	m.streaming = false
	m.assistantSealed = false
	if m.secretEntry != nil && !strings.HasPrefix(q, "/") {
		m.input.Reset()
		m.chatFollow = true
		return m.saveSecretEntry(q)
	}
	if m.secretEntry != nil && strings.HasPrefix(q, "/") && q != "/cancel" {
		m.clearSecretEntry()
		m.sysChat("configure: key entry cancelled")
	}
	if m.setupEntry != nil && !strings.HasPrefix(q, "/") {
		se := m.setupEntry
		m.clearSetupEntry()
		m.chatFollow = true
		if se.apply != nil {
			return se.apply(strings.TrimSpace(q))
		}
		return nil
	}
	if m.setupEntry != nil && strings.HasPrefix(q, "/") && q != "/cancel" {
		m.clearSetupEntry()
		m.sysChat("setup: cancelled")
	}
	if m.configureSession != nil && !strings.HasPrefix(q, "/") {
		m.ta.Reset()
		m.chatFollow = true
		m.msgs = append(m.msgs, chatMsg{role: "user", content: q})
		m.handleConfigureAnswer(q)
		return m.advanceConfigureSession()
	}
	if m.comp != nil && m.comp.c.Kind == "choices" && !m.busy && !strings.HasPrefix(q, "/") {
		if n, err := strconv.Atoi(q); err == nil {
			text, ferr := uicomp.Fill(m.comp.c, uicomp.Inputs{Choice: n - 1})
			if ferr != nil {
				m.sysChat(ferr.Error())
				return nil
			}
			c := m.comp
			m.comp = nil
			m.ta.Reset()
			m.chatFollow = true
			var none agent.RouteOverride
			return m.startTurn(text, none, "choices", uicomp.Meta(c.c, c.id))
		}
	}
	if q == "" {
		return nil
	}
	m.ta.Reset()
	m.chatFollow = true
	if strings.HasPrefix(q, "/") {
		return m.handleSlash(q)
	}
	if m.pendingClarify != nil {
		pc := m.pendingClarify
		m.pendingClarify = nil
		m.msgs = append(m.msgs, chatMsg{role: "user", content: q})
		enriched := strings.TrimSpace(pc.Original) + "\n\nAdditional context from user: " + q
		m.busy = true
		m.reqStart = time.Now()
		m.interrupted = false
		m.chatFollow = true
		m.appendFeed(cSys.Render("🔎 resuming research with your clarification"))
		rc := m.cfg.Research
		rctx, cancel := context.WithCancel(m.ctx)
		m.turnCancel = cancel
		return func() tea.Msg {
			report, err := rc.ResearchAfterClarify(rctx, enriched)
			cancel()
			return researchDoneMsg{report: report, err: err}
		}
	}
	q, routeOverride := agent.ParseRoutePrefix(q)
	if strings.TrimSpace(q) == "" {
		m.sysChat("!big and !local must be followed by a message")
		return nil
	}
	return m.startTurn(q, routeOverride, "", nil)
}

func (m *model) startTurn(q string, routeOverride agent.RouteOverride, via string, meta map[string]any) tea.Cmd {
	if via == "" {
		m.comp = nil
	}
	m.msgs = append(m.msgs, chatMsg{role: "user", content: q, at: time.Now(), via: via})
	m.busy = true
	m.reqStart = time.Now()
	m.interrupted = false
	m.err = ""
	ag := m.cfg.Agent
	turnCtx, cancel := context.WithCancel(m.ctx)
	m.turnCancel = cancel
	req := agent.TurnRequest{
		UserQuery: q, RouteSurface: agent.RouteSurfaceTUI, RouteOverride: routeOverride,
		Images: m.takeAttachments(q), Meta: meta,
	}
	if m.cfg.Goals != nil && m.cfg.Goals.Active() {
		req.LoopCeiling = m.cfg.Goals.LoopCeiling()
		req.NoJudge = true
	}
	return func() tea.Msg {
		res, err := ag.Turn(turnCtx, req)
		cancel()
		return turnDoneMsg{res: res, err: err}
	}
}

func (m *model) finalizeAssistant(response string) {
	if strings.TrimSpace(response) == "" {
		return
	}
	if n := len(m.msgs); n > 0 && m.msgs[n-1].role == "assistant" {
		last := &m.msgs[n-1]
		if len(last.tools) == 0 || !strings.HasSuffix(strings.TrimSpace(last.content), strings.TrimSpace(response)) {
			last.content = response
			for i := range last.tools {
				last.tools[i].pos = 0
			}
		}
		last.rendered = ""
		last.final = true
		return
	}
	m.msgs = append(m.msgs, chatMsg{role: "assistant", content: response, at: time.Now(), model: m.cfg.Model, final: true})
}

func (m *model) sealStreaming() {
	if m.streaming {
		if n := len(m.msgs); n > 0 && m.msgs[n-1].role == "assistant" {
			m.msgs[n-1].final = true
		}
	}
	m.streaming = false
}

func (m *model) settleToolRow(e agent.Event) {
	n := len(m.msgs)
	if n == 0 || m.msgs[n-1].role != "assistant" {
		return
	}
	rows := m.msgs[n-1].tools
	for i := range rows {
		t := &rows[i]
		if t.done || t.name != e.Tool || (e.ToolCallID != "" && t.id != "" && t.id != e.ToolCallID) {
			continue
		}
		t.done, t.isErr, t.result = true, e.IsErr, e.Result
		t.dur = e.Duration
		if t.dur == 0 {
			t.dur = time.Since(t.at)
		}
		return
	}
}

func (m *model) setFeed(on, save bool) {
	m.feedOff = !on
	if m.ready {
		m.resize(m.width, m.height)
		m.refresh()
	}
	if save && m.cfg.SaveFeed != nil {
		if err := m.cfg.SaveFeed(on); err != nil {
			m.appendFeed(cErr.Render("feed choice not saved: " + safeErr(err)))
		}
	}
}

func (m *model) interject(q string) {
	m.ta.Reset()
	m.chatFollow = true
	m.msgs = append(m.msgs, chatMsg{role: "user", content: q})
	m.appendFeed(cSys.Render("⏎ interjected — agent will address it, then resume"))
	images := m.takeAttachments(q)
	if m.cfg.Agent != nil {
		m.cfg.Agent.InterjectWithImages(q, images)
	}
}

func (m *model) interrupt() {
	if m.turnCancel != nil {
		m.turnCancel()
		m.turnCancel = nil
	}
	m.pending = nil
	m.interrupted = true
	m.appendFeed(cSys.Render("⏹ interrupting…"))
}

func (m *model) sysChat(s string) {
	m.msgs = append(m.msgs, chatMsg{role: "system", content: termText(s)})
}

func (m *model) sysChatStyled(plain, styled string) {
	m.msgs = append(m.msgs, chatMsg{role: "system", content: termText(plain), rendered: styledText(styled)})
}

func (m *model) handleSlash(line string) tea.Cmd {
	_, cmd, _ := slashParts(line)
	if c := slashCommandNamed(cmd); c != nil {
		return c.Run(m, line)
	}
	m.sysChat("unknown command " + cmd + " — try /help")
	return nil
}

func (m *model) showApproval(r ApprovalRequest) {
	r = safeApproval(r)
	note, dimNote := "", ""
	if r.Note != "" {
		note, dimNote = "  "+r.Note+"\n", "  "+cDim.Render(r.Note)+"\n"
	}
	if r.Once {
		m.sysChatStyled(
			fmt.Sprintf("⚠ approval needed — %s\n  %s\n%s  (action: %s)\n  /approve · /deny   (asked every time)", r.Category, r.Detail, note, r.Action),
			cErr.Render("⚠ approval needed — "+r.Category)+"\n"+
				"  "+cName.Render(r.Detail)+"\n"+dimNote+
				"  "+cDim.Render("action: "+r.Action)+"\n  "+
				cKey.Render("/approve")+cDim.Render(" · ")+cKey.Render("/deny")+cDim.Render("   (asked every time)"))
		return
	}
	plain := fmt.Sprintf("⚠ approval needed — %s\n  %s\n%s  (action: %s)\n  /approve · /approve session · /approve always · /deny",
		r.Category, r.Detail, note, r.Action)
	styled := cErr.Render("⚠ approval needed — "+r.Category) + "\n" +
		"  " + cName.Render(r.Detail) + "\n" + dimNote +
		"  " + cDim.Render("action: "+r.Action) + "\n  " +
		cKey.Render("/approve") + cDim.Render(" (once) · ") +
		cKey.Render("/approve session") + cDim.Render(" · ") +
		cKey.Render("/approve always") + cDim.Render(" · ") +
		cKey.Render("/deny")
	m.sysChatStyled(plain, styled)
}

func (m *model) hasPending(id string) bool {
	if id == "" {
		return false
	}
	for _, p := range m.pending {
		if p.ID == id {
			return true
		}
	}
	return false
}

func (m *model) dropPending(id string) {
	out := make([]ApprovalRequest, 0, len(m.pending))
	for _, p := range m.pending {
		if p.ID == id {
			continue
		}
		out = append(out, p)
	}
	m.pending = out
}

func (m *model) sendDecision(d ApprovalDecision) {
	if len(m.pending) == 0 {
		m.sysChat("nothing is awaiting approval")
		return
	}
	r := m.pending[0]
	m.pending = m.pending[1:]
	verb := map[ApprovalDecision]string{
		DenyOnce:       "denied",
		ApproveOnce:    "approved (once)",
		ApproveSession: "approved for this session",
		ApproveAlways:  "approved always (saved)",
	}[d]
	if m.cfg.ResolveApproval != nil {
		if !m.cfg.ResolveApproval(r.ID, d) {
			m.sysChat("already resolved elsewhere — " + r.Category)
			return
		}
		m.sysChat(verb + " — " + r.Category)
		return
	}
	select {
	case r.Reply <- d:
	default:
	}
	m.sysChat(verb + " — " + r.Category)
}

func (m *model) turnFeed(line string) {
	if m.inTurn {
		line = "  " + line
	}
	m.appendFeed(line)
}

func (m *model) applyEvent(e agent.Event) {
	e = safeEvent(e)
	if e.Source == "cron" {
		m.applyCronEvent(e)
		return
	}
	if e.Agent != "" || e.Kind == agent.EventBus {
		return
	}
	switch e.Kind {
	case agent.EventApprovalResolved:
		if e.Approval != nil && strings.HasPrefix(e.Approval.ID, "beside-") {
			m.turnFeed(cDim.Render("approval in " + oneLine(promptText(strings.TrimPrefix(e.Approval.ID, "beside-"))) + ": " + oneLine(promptText(e.Approval.Outcome))))
			break
		}
		if e.Approval != nil {
			m.dropPending(e.Approval.ID)
		}
	case agent.EventApprovalPending:
		if e.Approval != nil && strings.HasPrefix(e.Approval.ID, "beside-") {
			where := oneLine(promptText(strings.TrimPrefix(e.Approval.ID, "beside-")))
			m.turnFeed(cErr.Render("⏳ approval waiting in " + where + " (" + oneLine(promptText(e.Approval.Category)) + "): " + oneLine(promptText(e.Approval.Action)) + " — resolve it there"))
			break
		}
		if e.Approval != nil && !m.hasPending(e.Approval.ID) {
			r := safeApproval(ApprovalRequest{ID: e.Approval.ID, Category: e.Approval.Category, Action: e.Approval.Action, Detail: e.Approval.Detail, Note: e.Approval.Note, Once: e.Approval.Once})
			m.pending = append(m.pending, r)
			m.showApproval(r)
			m.turnFeed(cErr.Render("⚠ approval needed: " + r.Category))
		}
	case agent.EventTurnStart:
		head := time.Now().Format("15:04:05")
		if q := clip(oneLine(e.Text), 60); q != "" {
			head += " " + q
		} else {
			head += " turn start"
		}
		m.inTurn = false
		m.turnFeed(cDim.Render("▸ " + head))
		m.inTurn = true
	case agent.EventRoute:
		m.turnFeed(cDim.Render("route: " + clip(oneLine(e.Text), 140)))
	case agent.EventThinking:
		m.thinkSince, m.toolsSince = time.Now(), time.Time{}
	case agent.EventThought:
		m.thinkSince = time.Time{}
		line := "thought for " + formatElapsed(e.Duration)
		if e.IsErr {
			line += " (the call failed)"
		}
		m.turnFeed(cDim.Render(line))
	case agent.EventTurnEnd:
		m.thinkSince, m.toolsSince = time.Time{}, time.Time{}
		if e.Think > 0 || e.Tools > 0 {
			m.turnFeed(cDim.Render("turn " + formatElapsed(e.Duration) + " — thinking " + formatElapsed(e.Think) + " · tools " + formatElapsed(e.Tools)))
		}
		m.inTurn = false
	case agent.EventUsage:
		m.sessionTok += e.PromptTokens + e.CompletionTokens
		m.sessionTokIn += e.PromptTokens
		m.sessionTokOut += e.CompletionTokens
		if m.cfg.RecordUsage != nil {
			m.cfg.RecordUsage(e.PromptTokens, e.CompletionTokens, e.TraceID)
		}
	case agent.EventTeamBudget:
		if e.TeamBudget != nil && e.TeamBudget.TerminationReason != "" {
			m.turnFeed(cErr.Render("team " + e.Text))
		} else {
			m.turnFeed(cDim.Render(e.Text))
		}
	case agent.EventMemory:
		if e.Budget != nil {
			window := e.Budget.ContextWindow
			if window <= 0 {
				window = e.Budget.WritableBudget
			}
			if window > 0 {
				m.budgetPct = int(float64(e.Budget.Total) / float64(window) * 100)
				m.budgetUsed = e.Budget.Total
				m.budgetCap = window
				note := ""
				if e.Budget.CompactionRecommended {
					note = " " + cErr.Render("(compaction soon)")
				}
				m.turnFeed(cDim.Render(fmt.Sprintf("ctx %s tok (%d%%) · soul %s · sys %s · tools %s · working %s",
					humanTokens(e.Budget.Total), m.budgetPct, humanTokens(e.Budget.SoulTokens), humanTokens(e.Budget.SystemTokens),
					humanTokens(e.Budget.ToolTokens), humanTokens(e.Budget.WorkingTokens))) + note)
			}
		}
	case agent.EventToken:
		if msg := m.curAssistant(); msg != nil {
			if e.Iter != msg.iter && msg.content != "" && !strings.HasSuffix(msg.content, "\n") {
				msg.content += "\n\n"
			}
			msg.iter = e.Iter
			msg.content += e.Text
		}
	case agent.EventAssistant:
		if !m.streaming {
			if msg := m.curAssistant(); msg != nil {
				msg.content = e.Text
			}
		}
	case agent.EventSkills:
		m.turnFeed(cSys.Render("skills: " + clip(e.Text, 60)))
	case agent.EventToolCall:
		m.lastTool = e.Tool
		if m.toolsSince.IsZero() {
			m.toolsSince = time.Now()
		}
		m.turnFeed(cTool.Render("→ "+e.Tool) + " " + cDim.Render(clip(e.Args, 60)))
		if msg := m.curAssistant(); msg != nil {
			msg.tools = append(msg.tools, toolRow{id: e.ToolCallID, name: e.Tool, args: e.Args, at: time.Now(), pos: len(msg.content)})
		}
	case agent.EventToolResult:
		mark := cOK.Render("✓")
		if e.IsErr {
			mark = cErr.Render("✗")
		}
		m.turnFeed(fmt.Sprintf("%s %s %s", mark, cTool.Render(e.Tool), cDim.Render(clip(oneLine(e.Result), 70))))
		m.settleToolRow(e)
	case agent.EventValidation:
		m.turnFeed(cErr.Render("! invalid tool call " + e.Tool + ": " + clip(e.Text, 60)))
	case agent.EventCompact:
		m.turnFeed(cSys.Render("⊟ context compacted: " + e.Text))
	case agent.EventInterject:
		m.turnFeed(cSys.Render("↪ folding in your message: " + clip(e.Text, 60)))
	case agent.EventJudge:
		style := cSys
		if e.IsErr {
			style = cErr
		}
		m.turnFeed(style.Render("⚖ judge " + clip(e.Text, 80)))
		if strings.HasPrefix(e.Text, "sent back") {
			line := "⚖ judge: " + e.Text + " — your agent is trying again"
			m.sysChatStyled(line, cSys.Render(line))
		}
	case agent.EventIngest:
		m.turnFeed(cSys.Render("📥 " + clip(e.Text, 80)))
	case agent.EventFinal:
		m.sealStreaming()
		m.turnFeed(cDim.Render("answer ready"))
	case agent.EventTruncated:
		m.sealStreaming()
		m.turnFeed(cErr.Render("loop ceiling hit — synthesized"))
	case agent.EventStuck:
		m.sealStreaming()
		m.turnFeed(cErr.Render("stuck repeating the same tool calls — synthesized (/ceiling repeat to tune)"))
	case agent.EventError:
		m.err = e.Text
		m.turnFeed(cErr.Render("error: " + clip(e.Text, 80)))
	}
}

func (m *model) applyCronEvent(e agent.Event) {
	switch e.Kind {
	case agent.EventToolCall:
		m.appendFeed(cTool.Render("→ "+agent.CronTool(e.Tool)) + " " + cDim.Render(clip(e.Args, 60)))
	case agent.EventToolResult:
		mark := cOK.Render("✓")
		if e.IsErr {
			mark = cErr.Render("✗")
		}
		m.appendFeed(fmt.Sprintf("%s %s %s", mark, cTool.Render(agent.CronTool(e.Tool)), cDim.Render(clip(oneLine(e.Result), 70))))
	case agent.EventError:
		m.appendFeed(cErr.Render("cron error: " + clip(e.Text, 80)))
	case agent.EventFinal:
		m.appendFeed(cDim.Render("cron: job done"))
	}
}

func (m *model) applyTeamEvent(te TeamEvent) {
	te.AgentID, te.Event = termText(te.AgentID), safeEvent(te.Event)
	e := te.Event
	tag := "[" + te.AgentID + "]"
	if m.researchTimeline != nil {
		m.tallyTimelineToolEvent(te)
	}
	switch e.Kind {
	case agent.EventUsage:
		m.teamTok += e.PromptTokens + e.CompletionTokens
	case agent.EventTeamBudget:
		if e.TeamBudget != nil && e.TeamBudget.TerminationReason != "" {
			m.appendFeed(cErr.Render(tag + " " + e.Text))
		} else {
			m.appendFeed(cDim.Render(tag + " " + e.Text))
		}
	case agent.EventToolCall:
		m.appendFeed(cTool.Render(tag+" → "+e.Tool) + " " + cDim.Render(clip(e.Args, 50)))
	case agent.EventToolResult:
		mark := cOK.Render("✓")
		if e.IsErr {
			mark = cErr.Render("✗")
		}
		preview := strings.ReplaceAll(strings.ReplaceAll(e.Result, "\n", " "), "\r", " ")
		preview = strings.TrimSpace(preview)
		max := 80
		if e.IsErr {
			max = 140
		}
		if len(preview) > max {
			preview = preview[:max] + "…"
		}
		line := mark + " " + cDim.Render(tag+" "+e.Tool)
		if preview != "" {
			line += " " + cDim.Render(fmt.Sprintf("(%d) %s", len(e.Result), preview))
		}
		m.appendFeed(line)
	case agent.EventThought:
		m.appendFeed(cDim.Render(tag + " thought for " + formatElapsed(e.Duration)))
	case agent.EventFinal:
		m.appendFeed(cDim.Render(tag + " done"))
	case agent.EventError:
		m.appendFeed(cErr.Render(tag + " error: " + clip(e.Text, 80)))
	}
}

func (m *model) tallyTimelineToolEvent(te TeamEvent) {
	rt := m.researchTimeline
	if rt == nil {
		return
	}
	row := rt.agentByID[te.AgentID]
	if row == nil {
		row = &ResearchAgentRow{ID: te.AgentID, Status: "running"}
		rt.agentByID[te.AgentID] = row
		rt.Agents = append(rt.Agents, row)
	}
	switch te.Event.Kind {
	case agent.EventToolCall:
		row.NumTools++
	case agent.EventToolResult:
		if te.Event.IsErr {
			row.NumErr++
		} else {
			row.NumOK++
		}
	}
}

func (m *model) applyResearchTimeline(u ResearchTimelineUpdate) {
	u = safeTimeline(u)
	switch u.Kind {
	case "started":
		if u.Started == nil {
			return
		}
		m.researchTimeline = &researchTimelineState{
			Question:  u.Started.Question,
			Phase:     ResearchPhasePlanning,
			StartedAt: time.Now(),
			Total:     u.Total,
			agentByID: map[string]*ResearchAgentRow{},
		}
	case "plan":
		if m.researchTimeline == nil || u.Plan == nil {
			return
		}
		m.researchTimeline.Cycle = u.Cycle
		m.researchTimeline.Plan = u.Plan.SubQuestions
		m.researchTimeline.Phase = ResearchPhaseDispatch
		m.researchTimeline.Agents = nil
		m.researchTimeline.agentByID = map[string]*ResearchAgentRow{}
		for _, sq := range u.Plan.SubQuestions {
			row := &ResearchAgentRow{SubQ: sq, Status: "pending"}
			m.researchTimeline.Agents = append(m.researchTimeline.Agents, row)
		}
	case "wave":
		if m.researchTimeline == nil || u.Wave == nil {
			return
		}
		m.researchTimeline.WaveStatus = fmt.Sprintf("dispatched %d–%d of %d", u.Wave.From, u.Wave.To, u.Wave.Total)
	case "agent_status":
		if m.researchTimeline == nil || u.Agent == nil {
			return
		}
		rt := m.researchTimeline
		row := rt.agentByID[u.Agent.ID]
		if row == nil {
			for _, r := range rt.Agents {
				if r.ID == "" {
					row = r
					row.ID = u.Agent.ID
					rt.agentByID[u.Agent.ID] = row
					break
				}
			}
			if row == nil {
				row = &ResearchAgentRow{ID: u.Agent.ID}
				rt.agentByID[u.Agent.ID] = row
				rt.Agents = append(rt.Agents, row)
			}
		}
		if u.Agent.SubQ != "" {
			row.SubQ = u.Agent.SubQ
		}
		if u.Agent.Status != "" {
			row.Status = u.Agent.Status
		}
		if u.Agent.ResultLen > 0 {
			row.ResultLen = u.Agent.ResultLen
		}
	case "reflect_done":
		if m.researchTimeline == nil || u.Reflect == nil {
			return
		}
		m.researchTimeline.Phase = ResearchPhaseReflect
		m.researchTimeline.LastReflectGaps = u.Reflect.Gaps
	case "synth":
		if m.researchTimeline == nil || u.Synth == nil {
			return
		}
		if u.Synth.Starting {
			m.researchTimeline.Phase = ResearchPhaseSynth
		}
	case "done":
		if m.researchTimeline == nil || u.Done == nil {
			return
		}
		rt := m.researchTimeline
		switch u.Done.Status {
		case "interrupted":
			rt.Phase = ResearchPhaseInterrupt
		case "error":
			rt.Phase = ResearchPhaseError
		default:
			rt.Phase = ResearchPhaseDone
		}
		rt.DoneStatus = u.Done.Status
		rt.DoneError = u.Done.Error
		rt.DoneRefs = u.Done.NumRefs
		rt.DoneFinds = u.Done.NumFinds
		rt.DoneDuration = u.Done.Duration
	}
}

func (m *model) transcript() string {
	var b strings.Builder
	for _, msg := range m.msgs {
		b.WriteString(strings.ToUpper(msg.role) + ": " + msg.content + "\n\n")
	}
	return b.String()
}

func (m *model) copyTranscript() {
	txt := m.transcript()
	clipErr := clipboard.WriteAll(txt)
	saved := ""
	if m.cfg.SavePath != "" {
		if err := fsperm.WriteFile(m.cfg.SavePath, []byte(txt)); err == nil {
			saved = m.cfg.SavePath
		}
	}
	switch {
	case clipErr == nil && saved != "":
		m.appendFeed(cSys.Render("copied transcript → clipboard + " + saved))
	case clipErr == nil:
		m.appendFeed(cSys.Render("copied transcript → clipboard"))
	case saved != "":
		m.appendFeed(cSys.Render("clipboard unavailable; saved → " + saved))
	default:
		m.appendFeed(cErr.Render("copy failed: " + clipErr.Error()))
	}
}

func (m *model) appendFeed(line string) {
	m.feedLines = append(m.feedLines, line)
	if len(m.feedLines) > 500 {
		m.feedLines = m.feedLines[len(m.feedLines)-500:]
	}
}

func (m *model) resize(w, h int) {
	m.width, m.height = w, h
	bodyH := h - 6
	if bodyH < 3 {
		bodyH = 3
	}
	feedW := w / 3
	if feedW < 24 {
		feedW = 24
	}
	if m.feedOff {
		feedW = 0
	}
	chatW := w - feedW - 3 - chatGutter
	if chatW < 20 {
		chatW = 20
	}
	if !m.ready {
		m.chat = viewport.New(chatW, bodyH)
		m.feed = viewport.New(feedW, bodyH)
	} else {
		m.chat.Width, m.chat.Height = chatW, bodyH
		m.feed.Width, m.feed.Height = feedW, bodyH
	}
	m.ta.SetWidth(chatW)
	m.ta.SetHeight(3)
	m.input.Width = chatW
}

func (m *model) clearFeed() {
	m.msgs = nil
	m.feedLines = nil
	m.chatFollow = true
	m.feedFollow = true
	m.refresh()
}

func (m *model) refresh() {
	if !m.ready {
		return
	}
	m.chat.SetContent(m.renderChat())
	if m.chatFollow {
		m.chat.GotoBottom()
	}
	m.feed.SetContent(m.renderFeed())
	if m.feedFollow {
		m.feed.GotoBottom()
	}
}

func (m *model) scrollChat(lines int) {
	if lines < 0 {
		m.chat.ScrollUp(-lines)
	} else {
		m.chat.ScrollDown(lines)
	}
	m.chatFollow = m.chat.AtBottom()
}

func (m *model) scrollFeed(lines int) {
	if lines < 0 {
		m.feed.ScrollUp(-lines)
	} else {
		m.feed.ScrollDown(lines)
	}
	m.feedFollow = m.feed.AtBottom()
}

func (m *model) pageStep() int {
	if s := m.chat.Height - 1; s > 1 {
		return s
	}
	return 1
}

func (m *model) renderChat() string {
	w := m.chat.Width
	var b strings.Builder
	seenTurn := false
	for i := range m.msgs {
		msg := &m.msgs[i]
		switch msg.role {
		case "user":
			if seenTurn {
				b.WriteString(pal.Rule.Render(strings.Repeat("─", max1(w))) + "\n\n")
			}
			seenTurn = true
			b.WriteString(m.turnBlock(msg, w) + "\n\n")
		case "assistant":
			seenTurn = true
			b.WriteString(m.turnBlock(msg, w))
			if live := m.liveLine(i); live != "" {
				b.WriteString("\n  " + live)
			}
			b.WriteString("\n\n")
		default:
			disp := msg.rendered
			if disp == "" {
				disp = msg.content
			}
			b.WriteString(wrap(disp, w) + "\n\n")
		}
	}
	return b.String()
}

const blockIndent = 2

func (m *model) turnBlock(msg *chatMsg, w int) string {
	done := 0
	for _, t := range msg.tools {
		if t.done {
			done++
		}
	}
	key := fmt.Sprintf("%d|%t|%d|%d|%d|%t", w, msg.final, len(msg.content), len(msg.tools), done, m.toolsOpen)
	if msg.cache != "" && msg.cacheKey == key {
		return msg.cache
	}
	var b strings.Builder
	b.WriteString(m.blockHeader(msg))
	inner := w - blockIndent
	if inner < 10 {
		inner = 10
	}
	pad := strings.Repeat(" ", blockIndent)
	body := ""
	if msg.role == "user" {
		body = wrap(msg.content, inner)
	} else {
		body = m.assistantBody(msg, inner)
	}
	if body != "" {
		for _, line := range strings.Split(body, "\n") {
			b.WriteString("\n" + pad + line)
		}
	}
	msg.cache, msg.cacheKey = b.String(), key
	return msg.cache
}

func (m *model) blockHeader(msg *chatMsg) string {
	who := cUser.Render("you")
	if msg.role == "assistant" {
		who = cAgent.Render("tenant")
	}
	h := pal.Glyph.Render("●") + " " + who
	if !msg.at.IsZero() {
		h += pal.Time.Render(" · " + msg.at.Format("15:04"))
	}
	if msg.role == "assistant" && msg.model != "" {
		h += pal.Time.Render(" · " + msg.model)
	}
	if msg.via != "" {
		h += pal.Time.Render(" · via " + msg.via)
	}
	return h
}

func (m *model) assistantBody(msg *chatMsg, w int) string {
	var parts []string
	start := 0
	for i, t := range msg.tools {
		pos := min(max(t.pos, start), len(msg.content))
		if seg := msg.content[start:pos]; strings.TrimSpace(seg) != "" {
			parts = append(parts, m.renderText(seg, w, true))
		}
		parts = append(parts, m.toolRowLines(t, w))
		start = pos
		_ = i
	}
	if seg := msg.content[start:]; strings.TrimSpace(seg) != "" {
		parts = append(parts, m.renderText(seg, w, msg.final))
	}
	return strings.Join(parts, "\n")
}

func (m *model) renderText(text string, w int, complete bool) string {
	text = strings.TrimSpace(text)
	if complete {
		return markdownANSI(text, w, pal.markdown)
	}
	head, tail := "", text
	if i := strings.LastIndex(text, "\n\n"); i >= 0 {
		head, tail = text[:i], strings.TrimSpace(text[i+2:])
	}
	out := ""
	if head != "" {
		out = markdownANSI(head, w, pal.markdown)
	}
	if tail != "" {
		if out != "" {
			out += "\n\n"
		}
		out += wrap(tail, w)
	}
	return out
}

func (m *model) toolRowLines(t toolRow, w int) string {
	if comp, ok := m.componentLines(t, w); ok {
		return comp
	}
	head := pal.Glyph.Render("⏺") + " " + cTool.Render(t.name) + cDim.Render("("+clip(t.args, 48)+")")
	switch {
	case !t.done:
		head += " " + cDim.Render("…")
	case t.isErr:
		head += " " + cErr.Render("✗") + cDim.Render(" "+formatElapsed(t.dur))
	default:
		head += " " + cOK.Render("✓") + cDim.Render(" "+formatElapsed(t.dur)+" · "+clip(t.result, max(10, w-40)))
	}
	if !t.done || (!m.toolsOpen && !t.isErr) {
		return head
	}
	lines := []string{head}
	add := func(label, text string, limit int) {
		text = strings.TrimSpace(text)
		if text == "" {
			return
		}
		body := strings.Split(wrap(text, max(10, w-4)), "\n")
		if len(body) > limit {
			body = append(body[:limit], cDim.Render(fmt.Sprintf("… %d more lines (see /logs)", len(body)-limit)))
		}
		for i, l := range body {
			mark := "  "
			if i == 0 {
				mark = pal.Time.Render("⎿ ")
			}
			lines = append(lines, "  "+mark+l)
		}
		_ = label
	}
	add("args", t.args, 6)
	if t.isErr {
		add("error", cErr.Render(oneLine(t.result)), 8)
	} else {
		add("result", t.result, 20)
	}
	return strings.Join(lines, "\n")
}

func (m *model) liveLine(i int) string {
	if !m.busy || i != len(m.msgs)-1 || m.msgs[i].final {
		return ""
	}
	switch {
	case !m.thinkSince.IsZero():
		return cDim.Render(m.spin.View() + "thinking… " + formatElapsed(time.Since(m.thinkSince)))
	case !m.toolsSince.IsZero():
		name := m.lastTool
		if name != "" {
			name += " "
		}
		return cDim.Render(m.spin.View() + name + "… " + formatElapsed(time.Since(m.toolsSince)))
	}
	return ""
}

func (m *model) curAssistant() *chatMsg {
	if m.assistantSealed {
		return nil
	}
	if n := len(m.msgs); !m.streaming || n == 0 || m.msgs[n-1].role != "assistant" {
		m.msgs = append(m.msgs, chatMsg{role: "assistant", at: time.Now(), model: m.cfg.Model})
		m.streaming = true
	}
	return &m.msgs[len(m.msgs)-1]
}

func (m *model) renderFeed() string {
	title := feedTitleStyle.Render("activity")
	parts := []string{title}
	if m.researchTimeline != nil {
		parts = append(parts, renderResearchTimeline(m.researchTimeline), strings.Repeat("─", 30))
	}
	parts = append(parts, strings.Join(m.feedLines, "\n"))
	return strings.Join(parts, "\n")
}

func renderResearchTimeline(rt *researchTimelineState) string {
	if rt == nil {
		return ""
	}
	var elapsed string
	if !rt.StartedAt.IsZero() {
		d := time.Since(rt.StartedAt).Round(time.Second)
		if rt.Phase == ResearchPhaseDone || rt.Phase == ResearchPhaseError || rt.Phase == ResearchPhaseInterrupt {
			if rt.DoneDuration > 0 {
				d = rt.DoneDuration.Round(time.Second)
			}
		}
		elapsed = d.String()
	}
	phaseIcon, phaseStyle := researchPhaseGlyph(rt.Phase)
	cycle := ""
	if rt.Cycle > 0 {
		cycle = fmt.Sprintf("cycle %d/%d", rt.Cycle, max1(rt.Total))
	} else {
		cycle = "plan…"
	}
	q := clip(rt.Question, 40)
	header := fmt.Sprintf("%s %s · %s · %s",
		phaseStyle.Render(phaseIcon+" "+string(rt.Phase)),
		cName.Render(q), cDim.Render(cycle), cDim.Render(elapsed))
	var b strings.Builder
	b.WriteString(feedTitleStyle.Render("research") + "\n")
	b.WriteString(header + "\n")

	switch rt.Phase {
	case ResearchPhaseDispatch:
		if rt.WaveStatus != "" {
			b.WriteString(cDim.Render("  "+rt.WaveStatus) + "\n")
		}
	case ResearchPhaseReflect:
		if len(rt.LastReflectGaps) > 0 {
			b.WriteString(cDim.Render(fmt.Sprintf("  reflecting → %d follow-up(s)", len(rt.LastReflectGaps))) + "\n")
		} else {
			b.WriteString(cDim.Render("  reflecting on gaps…") + "\n")
		}
	case ResearchPhaseSynth:
		b.WriteString(cDim.Render("  synthesizing final report…") + "\n")
	case ResearchPhaseDone:
		b.WriteString(cOK.Render(fmt.Sprintf("  ✦ done — %d finding(s), %d ref(s)", rt.DoneFinds, rt.DoneRefs)) + "\n")
	case ResearchPhaseError:
		b.WriteString(cErr.Render("  ✗ "+clip(rt.DoneError, 70)) + "\n")
	case ResearchPhaseInterrupt:
		b.WriteString(cSys.Render("  ⏹ interrupted") + "\n")
	}

	for i, row := range rt.Agents {
		statusGlyph, statusStyle := researchAgentGlyph(row.Status)
		num := fmt.Sprintf("%d.", i+1)
		sub := clip(row.SubQ, 50)
		if sub == "" {
			sub = cDim.Render("(awaiting plan)")
		}
		tally := ""
		if row.NumTools > 0 || row.NumErr > 0 {
			tally = fmt.Sprintf("%d tools", row.NumTools)
			if row.NumErr > 0 {
				tally += fmt.Sprintf(", %d ✗", row.NumErr)
			}
			if row.ResultLen > 0 {
				tally += fmt.Sprintf(", %dch", row.ResultLen)
			}
		}
		line := "  " + cDim.Render(num) + " " + statusStyle.Render(statusGlyph) + " " + sub
		if tally != "" {
			line += " " + cDim.Render("("+tally+")")
		}
		b.WriteString(line + "\n")
	}
	return strings.TrimRight(b.String(), "\n")
}

func researchPhaseGlyph(p ResearchPhase) (string, lipgloss.Style) {
	switch p {
	case ResearchPhasePlanning:
		return "📝", cSys
	case ResearchPhaseDispatch:
		return "⚡", cTool
	case ResearchPhaseReflect:
		return "🔁", cSys
	case ResearchPhaseSynth:
		return "✍", cSys
	case ResearchPhaseDone:
		return "✦", cOK
	case ResearchPhaseError:
		return "✗", cErr
	case ResearchPhaseInterrupt:
		return "⏹", cSys
	case ResearchPhaseClarify:
		return "🤔", cSys
	}
	return "·", cDim
}

func researchAgentGlyph(s string) (string, lipgloss.Style) {
	switch s {
	case "running":
		return "↺", cTool
	case "done":
		return "✓", cOK
	case "error":
		return "✗", cErr
	case "truncated":
		return "!", cSys
	case "pending":
		return "·", cDim
	}
	return "·", cDim
}

func max1(n int) int {
	if n < 1 {
		return 1
	}
	return n
}

func (m *model) statusBar() string {
	state := "idle"
	if m.busy {
		state = m.spin.View() + "working — type to steer · esc to stop"
	}
	if len(m.pending) > 0 {
		state = "⚠ awaiting /approve"
	}
	left := fmt.Sprintf(" %s · %s/%s · agent=%s", state, m.cfg.Backend, m.cfg.Model, m.cfg.AgentID)
	right := ""
	if m.lastTool != "" {
		right = "tool:" + m.lastTool + " "
	}
	if m.ready && !m.chatFollow {
		right = fmt.Sprintf("↑%d%% (PgDn↓) · ", int(m.chat.ScrollPercent()*100)) + right
	}
	gap := m.width - lipgloss.Width(left) - lipgloss.Width(right)
	if gap < 1 {
		gap = 1
	}
	return statusBarStyle.Width(m.width).Render(left + strings.Repeat(" ", gap) + right)
}

func (m *model) contextIndicator() string {
	bar := ctxBar(m.budgetPct, 12)
	s := fmt.Sprintf("ctx %s %d%% %s/%s · session %s", bar, m.budgetPct, humanTokens(m.budgetUsed), humanTokens(m.budgetCap), humanTokens(m.sessionTok))
	if m.teamTok > 0 {
		s += cDim.Render(" · team " + humanTokens(m.teamTok))
	}
	return s + " tok"
}

func (m *model) tokenCounter() string {
	if m.sessionTokIn == 0 && m.sessionTokOut == 0 {
		return ""
	}
	return cDim.Render(fmt.Sprintf("↑%s ↓%s", humanTokens(m.sessionTokIn), humanTokens(m.sessionTokOut))) + " "
}

func (m *model) reqTimer() string {
	if !m.busy || m.reqStart.IsZero() {
		return ""
	}
	s := "⏱ " + formatElapsed(time.Since(m.reqStart))
	switch {
	case !m.thinkSince.IsZero():
		s += " · thinking… " + formatElapsed(time.Since(m.thinkSince))
	case !m.toolsSince.IsZero():
		s += " · tools… " + formatElapsed(time.Since(m.toolsSince))
	}
	return cDim.Render(s)
}

func formatElapsed(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	if d < time.Minute {
		return fmt.Sprintf("%.1fs", d.Seconds())
	}
	total := int(d.Seconds())
	h, m, s := total/3600, (total%3600)/60, total%60
	if h > 0 {
		return fmt.Sprintf("%d:%02d:%02d", h, m, s)
	}
	return fmt.Sprintf("%d:%02d", m, s)
}

func ctxBar(pct, width int) string {
	if pct < 0 {
		pct = 0
	}
	filled := pct * width / 100
	if filled > width {
		filled = width
	}
	st := cOK
	switch {
	case pct >= 85:
		st = cErr
	case pct >= 60:
		st = cSys
	}
	return cDim.Render("[") + st.Render(strings.Repeat("█", filled)) +
		cDim.Render(strings.Repeat("░", width-filled)+"]")
}

func humanTokens(n int) string {
	switch {
	case n >= 1_000_000:
		return fmt.Sprintf("%.1fM", float64(n)/1e6)
	case n >= 1_000:
		return fmt.Sprintf("%.1fk", float64(n)/1e3)
	default:
		return fmt.Sprintf("%d", n)
	}
}

func (m *model) View() string {
	if !m.ready {
		return "starting tenant…"
	}
	left := m.chat.View()
	if m.logs != nil {
		left = m.renderLogs()
	}
	body := lipgloss.JoinHorizontal(lipgloss.Top, chatPad.Render(left), paneBorder.Render(""), m.feed.View())
	if m.feedOff {
		body = chatPad.Render(left)
	}
	gutter := strings.Repeat(" ", chatGutter)
	helps := []string{
		gutter + "Enter send · Ctrl+V image · /help · PgUp/PgDn scroll · Ctrl-O tools · Alt-F feed · Ctrl-Y copy · /exit quit",
		gutter + "/help · Ctrl-O tools · Alt-F feed · /exit quit",
		gutter + "/help · /exit quit",
		"",
	}
	if n := m.pendingImages(); n > 0 {
		helps = []string{gutter + fmt.Sprintf("📎 %d attached · Backspace removes an [image] tag", n), gutter + fmt.Sprintf("📎 %d attached", n), ""}
	}
	ctx := m.contextIndicator()
	right := m.tokenCounter() + ctx
	if t := m.reqTimer(); t != "" {
		right = t + " " + right
	}
	if m.selectMode {
		right = cOK.Render("✂ SELECT — drag to copy · Ctrl+S/Esc to exit") + " " + right
	}
	help := helps[len(helps)-1]
	for _, h := range helps {
		if lipgloss.Width(h)+lipgloss.Width(right)+2 <= m.width {
			help = h
			break
		}
	}
	gap := max(1, m.width-lipgloss.Width(help)-lipgloss.Width(right)-1)
	footer := lipgloss.NewStyle().MaxWidth(m.width).Render(cDim.Render(help) + strings.Repeat(" ", gap) + right + " ")
	var inputArea string
	if m.secretEntry != nil || m.setupEntry != nil || m.configureSession != nil {
		inputArea = m.input.View()
	} else {
		inputArea = m.ta.View()
	}
	if m.picker != nil {
		inputArea = m.renderPicker()
	} else if m.logs != nil {
		inputArea = m.logsHint()
	}
	return m.statusBar() + "\n" + body + "\n" + chatPad.Render(inputArea) + "\n" + footer
}

func clip(s string, n int) string {
	s = oneLine(s)
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

func wrap(s string, width int) string {
	if width <= 0 {
		return s
	}
	var out strings.Builder
	for i, line := range strings.Split(s, "\n") {
		if i > 0 {
			out.WriteByte('\n')
		}
		out.WriteString(wrapLine(line, width))
	}
	return out.String()
}

func wrapLine(line string, width int) string {
	var toks []string
	var cur strings.Builder
	for i := 0; i < len(line); {
		if line[i] == 0x1b {
			j := escapeEnd(line, i)
			cur.WriteString(line[i:j])
			i = j
			continue
		}
		r, size := utf8.DecodeRuneInString(line[i:])
		cur.WriteString(line[i : i+size])
		i += size
		if r == ' ' {
			toks = append(toks, cur.String())
			cur.Reset()
		}
	}
	if cur.Len() > 0 {
		toks = append(toks, cur.String())
	}
	var out strings.Builder
	col := 0
	for _, t := range toks {
		tw := visibleRunes(t)
		if col > 0 && col+tw > width {
			out.WriteByte('\n')
			col = 0
		}
		if tw <= width {
			out.WriteString(t)
			col += tw
			continue
		}
		for i := 0; i < len(t); {
			if t[i] == 0x1b {
				j := escapeEnd(t, i)
				out.WriteString(t[i:j])
				i = j
				continue
			}
			r, size := utf8.DecodeRuneInString(t[i:])
			cw := lipgloss.Width(string(r))
			if col > 0 && col+cw > width {
				out.WriteByte('\n')
				col = 0
			}
			out.WriteString(t[i : i+size])
			i += size
			col += cw
		}
	}
	return out.String()
}

func escapeEnd(s string, i int) int {
	j := i + 1
	if j < len(s) && s[j] == '[' {
		j++
		for j < len(s) && (s[j] < '@' || s[j] > '~') {
			j++
		}
		if j < len(s) {
			j++
		}
	}
	return j
}

func visibleRunes(s string) int { return lipgloss.Width(s) }

type listPicker struct {
	title       string
	hint        string
	items       []string
	selected    int
	currentMark string
	onSelect    func(choice string) tea.Cmd
	onCancel    func() tea.Cmd
}

type pickerStartMsg struct {
	picker *listPicker
}

func startPickerCmd(p *listPicker) tea.Cmd {
	return func() tea.Msg { return pickerStartMsg{picker: p} }
}

func (m *model) handlePickerKey(msg tea.KeyMsg) tea.Cmd {
	p := m.picker
	if p == nil || len(p.items) == 0 {
		m.picker = nil
		return nil
	}
	switch msg.String() {
	case "up", "k":
		p.selected--
		if p.selected < 0 {
			p.selected = len(p.items) - 1
		}
	case "down", "j":
		p.selected++
		if p.selected >= len(p.items) {
			p.selected = 0
		}
	case "home", "g":
		p.selected = 0
	case "end", "G":
		p.selected = len(p.items) - 1
	case "enter":
		choice := p.items[p.selected]
		onSelect := p.onSelect
		m.picker = nil
		if onSelect != nil {
			return onSelect(choice)
		}
	case "esc", "ctrl+c":
		onCancel := p.onCancel
		m.picker = nil
		if onCancel != nil {
			return onCancel()
		}
		m.sysChat("cancelled")
	}
	return nil
}

func (m *model) renderPicker() string {
	p := m.picker
	if p == nil {
		return ""
	}
	_ = m.width
	var b strings.Builder
	b.WriteString(cHeading.Render("⇣ "+p.title) + "\n")
	for i, item := range p.items {
		var line string
		marker := "  "
		if i == p.selected {
			marker = "▶ "
		}
		text := item
		if p.currentMark != "" && item == p.currentMark {
			text = item + cDim.Render("  (current)")
		}
		if i == p.selected {
			line = cOK.Render(marker + text)
		} else {
			line = "  " + text
		}
		b.WriteString(line + "\n")
	}
	if p.hint != "" {
		b.WriteString("\n" + cDim.Render(p.hint))
	} else {
		b.WriteString("\n" + cDim.Render("↑/↓ select · enter pick · esc cancel"))
	}
	return b.String()
}

func pickerIndexOf(items []string, target string) int {
	if target == "" {
		return 0
	}
	for i, it := range items {
		if it == target {
			return i
		}
	}
	return 0
}
