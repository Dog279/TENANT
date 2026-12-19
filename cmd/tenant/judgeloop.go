package main

import (
	"context"
	"fmt"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"tenant/internal/agent"
	"tenant/internal/config"
	"tenant/internal/model/systemone"
)

type judgeKind struct {
	label    string
	endpoint string
	model    string
}

var judgeKinds = map[string]judgeKind{
	"clef": {label: "Clef", model: "clef-flash"},
}

var judgeKindOrder = []string{"clef"}

const judgeCredID = "judge"

const (
	judgeDefaultKind   = "clef"
	judgeDefaultModel  = "clef-flash"
	judgeDefaultRounds = config.JudgeDefaultRounds
	judgeProbeTimeout  = 20 * time.Second
	judgeKeepOutputs   = 8
	judgeInputChars    = 200
	judgeOutputChars   = 400
	judgeTextChars     = 3000
	judgeStateChars    = 12000
	judgeCallOverhead  = 50
)

var (
	judgeTriageQs = map[string]systemone.Question{
		"kind": {Type: systemone.Choice, Instructions: "What does the user want from an AI agent that can run tools on their computer?",
			Criteria: map[string]string{
				"chat":     "Small talk, thanks, or a greeting; nothing to do",
				"question": "A question answered from knowledge, with nothing to change or look up",
				"task":     "Work to do: look something up, run, change, create, fix or check something",
			}},
	}
	judgeCheckQs = map[string]systemone.Question{
		"done":                {Type: systemone.Noul, Instructions: "Did the assistant fully complete what the user asked?"},
		"every_part":          {Type: systemone.Noul, Instructions: "Did the assistant address every part of the user's request?"},
		"claims_without_tool": {Type: systemone.Noul, Instructions: "Does final_answer say it performed an action (like deleting, writing, sending or changing something) for which there is no matching tool call in tool_calls?"},
		"gave_up":             {Type: systemone.Noul, Instructions: "Did the assistant stop and ask the user, or hand the work back, when it could have done it itself?"},
	}
)

type judgeCheck struct {
	id    string
	pass  bool
	nudge string
}

var judgeChecks = []judgeCheck{
	{"done", true, "A check found the request isn't fully done. Re-read what the user asked, finish what's missing, then answer."},
	{"every_part", true, "A check found the request isn't fully done. Re-read what the user asked, finish what's missing, then answer."},
	{"claims_without_tool", false, "Your answer says things were done that no tool call shows. Do them with tools now, or say plainly they weren't done."},
	{"gave_up", false, "You handed the work back to the user. Do it yourself unless you truly need their input; if you do, say exactly what you need."},
}

type judgeLoop struct {
	cfgDir string
	mu     sync.Mutex
	state  atomic.Pointer[judgeLoopState]
}

type judgeLoopState struct {
	on     bool
	kind   string
	client *systemone.Client
	rounds int
	bad    string
}

func judgeLoopFor(c *commonFlags) *judgeLoop {
	var jc *config.Judge
	if c.lc != nil {
		jc = c.lc.Judge
	}
	return newJudgeLoop(c.cfgDir, jc)
}

func newJudgeLoop(cfgDir string, c *config.Judge) *judgeLoop {
	j := &judgeLoop{cfgDir: cfgDir}
	j.state.Store(judgeStateFrom(c, judgeSavedKey(cfgDir)))
	return j
}

func judgeSavedKey(cfgDir string) string {
	creds, err := loadCredentials(cfgDir)
	if err != nil {
		return ""
	}
	return creds.Get(judgeCredID)
}

func judgeStateFrom(c *config.Judge, key string) *judgeLoopState {
	if c == nil {
		return &judgeLoopState{kind: judgeDefaultKind, client: &systemone.Client{Model: judgeDefaultModel, Key: key}, rounds: judgeDefaultRounds}
	}
	kind := strings.ToLower(strings.TrimSpace(c.Kind))
	if kind == "" {
		kind = judgeDefaultKind
	}
	st := &judgeLoopState{kind: kind, client: &systemone.Client{Endpoint: c.Endpoint, Model: c.Model, Key: key}, rounds: c.RoundsOrDefault()}
	k, ok := judgeKinds[kind]
	if !ok {
		st.bad = fmt.Sprintf("unknown kind %q in config.json (known: %s)", c.Kind, strings.Join(judgeKindOrder, ", "))
		return st
	}
	if st.client.Model == "" {
		st.client.Model = k.model
	}
	st.on = c.Enabled && c.Endpoint != ""
	return st
}

func judgeKindOf(kind string) (judgeKind, error) {
	kind = strings.ToLower(strings.TrimSpace(kind))
	if kind == "" {
		kind = judgeDefaultKind
	}
	k, ok := judgeKinds[kind]
	if !ok {
		return judgeKind{}, fmt.Errorf("unknown judge kind %q (known: %s)", kind, strings.Join(judgeKindOrder, ", "))
	}
	return k, nil
}

func (j *judgeLoop) live() (*judgeLoopState, error) {
	s := j.state.Load()
	if !s.on {
		return nil, agent.ErrJudgeOff
	}
	return s, nil
}

func (j *judgeLoop) Triage(ctx context.Context, prompt string) (bool, agent.JudgeUsage, error) {
	s, err := j.live()
	if err != nil {
		return false, agent.JudgeUsage{}, err
	}
	a, use, err := s.client.Decide(ctx, "User: "+cut(prompt, judgeTextChars), judgeTriageQs)
	if err != nil {
		return false, agent.JudgeUsage{}, err
	}
	if t := a["kind"].Type; t != systemone.Choice {
		return false, agent.JudgeUsage{}, fmt.Errorf("the judge answered kind as %q, not a choice: is it a System One decision model?", t)
	}
	return a["kind"].Choice == "task", agent.JudgeUsage{Model: s.client.Model, InputTokens: use.InputTokens}, nil
}

func (j *judgeLoop) Check(ctx context.Context, ex agent.Exchange) (agent.Verdict, error) {
	s, err := j.live()
	if err != nil {
		return agent.Verdict{}, err
	}
	a, use, err := s.client.Decide(ctx, judgeState(ex), judgeCheckQs)
	if err != nil {
		return agent.Verdict{}, err
	}
	for _, c := range judgeChecks {
		if t := a[c.id].Type; t != systemone.Noul {
			return agent.Verdict{}, fmt.Errorf("the judge answered %s as %q, not yes/no: is it a System One decision model?", c.id, t)
		}
	}
	v := judgeVerdict(a)
	v.Use = agent.JudgeUsage{Model: s.client.Model, InputTokens: use.InputTokens}
	return v, nil
}

func (j *judgeLoop) MaxRounds() int { return j.state.Load().rounds }

func judgeVerdict(a map[string]systemone.Answer) agent.Verdict {
	var failed, nudges []string
	for _, c := range judgeChecks {
		p := a[c.id].Noul
		if (p >= 0.5) != c.pass {
			failed = append(failed, fmt.Sprintf("%s %.2f", c.id, p))
			if !containsStr(nudges, c.nudge) {
				nudges = append(nudges, c.nudge)
			}
		}
	}
	if len(failed) == 0 {
		return agent.Verdict{Done: true, Summary: fmt.Sprintf("done %.2f", a["done"].Noul)}
	}
	return agent.Verdict{Summary: strings.Join(failed, ", "), Nudge: strings.Join(nudges, " ")}
}

type judgeCall struct {
	Tool   string `json:"tool"`
	Input  string `json:"input"`
	Output string `json:"output,omitempty"`
	Failed bool   `json:"failed,omitempty"`
}

type judgeStateJSON struct {
	UserRequest string      `json:"user_request"`
	FinalAnswer string      `json:"final_answer"`
	ToolCalls   []judgeCall `json:"tool_calls"`
	Skipped     int         `json:"earlier_tool_calls_not_listed,omitempty"`
}

func judgeState(ex agent.Exchange) judgeStateJSON {
	st := judgeStateJSON{UserRequest: cut(ex.Request, judgeTextChars), FinalAnswer: cut(ex.Answer, judgeTextChars)}
	budget := judgeStateChars - len(st.UserRequest) - len(st.FinalAnswer)
	var kept []judgeCall
	for i := len(ex.Tools) - 1; i >= 0; i-- {
		t := ex.Tools[i]
		c := judgeCall{Tool: t.Call.Name, Input: cut(string(t.Call.Arguments), judgeInputChars), Failed: t.IsError}
		if len(kept) < judgeKeepOutputs {
			c.Output = cut(t.Result, judgeOutputChars)
		}
		n := len(c.Tool) + len(c.Input) + len(c.Output) + judgeCallOverhead
		if n > budget {
			break
		}
		budget -= n
		kept = append(kept, c)
	}
	st.Skipped = len(ex.Tools) - len(kept)
	st.ToolCalls = make([]judgeCall, len(kept))
	for i, c := range kept {
		st.ToolCalls[len(kept)-1-i] = c
	}
	return st
}

func (j *judgeLoop) Status() string {
	s := j.state.Load()
	key := "no key"
	if s.client.Key != "" {
		key = "a key is saved"
	}
	if s.bad != "" {
		return "judge: off — " + s.bad + "; /judge use clef sets it up again"
	}
	if s.client.Endpoint == "" {
		return "judge: not set up — /judge use clef to point it at a System One server"
	}
	if !s.on {
		return fmt.Sprintf("judge: off — %s (%s) at %s, %s", s.client.Model, s.kind, s.client.Endpoint, key)
	}
	return fmt.Sprintf("judge: on — %s (%s) at %s, %s; triages each prompt and checks tasks, up to %d rounds", s.client.Model, s.kind, s.client.Endpoint, key, s.rounds)
}

func (j *judgeLoop) Saved() (endpoint string, hasKey bool) {
	s := j.state.Load()
	return s.client.Endpoint, s.client.Key != ""
}

type judgeSetup struct {
	kind, endpoint, model string
	key                   string
	setKey                bool
	on                    bool
	rounds                int
	surface               string
}

func (j *judgeLoop) Use(kind, endpoint, modelID string) (string, error) {
	return j.apply(judgeSetup{kind: kind, endpoint: endpoint, model: modelID, on: true})
}

func (j *judgeLoop) Setup(kind, endpoint, key, modelID string) (string, error) {
	return j.apply(judgeSetup{kind: kind, endpoint: endpoint, model: modelID, key: key, setKey: true, on: true, surface: surfaceTUI})
}

func (j *judgeLoop) apply(s judgeSetup) (string, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	k, err := judgeKindOf(s.kind)
	if err != nil {
		return "", err
	}
	kind := strings.ToLower(strings.TrimSpace(s.kind))
	if kind == "" {
		kind = judgeDefaultKind
	}
	cur := j.state.Load()
	endpoint := strings.TrimSpace(s.endpoint)
	if endpoint == "" {
		endpoint = cur.client.Endpoint
	}
	if endpoint == "" {
		endpoint = k.endpoint
	}
	modelID := strings.TrimSpace(s.model)
	if modelID == "" {
		modelID = k.model
	}
	if u, err := url.Parse(endpoint); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "", fmt.Errorf("the judge needs a System One server's address, like http://host:30000")
	}
	rounds := cur.rounds
	if s.rounds != 0 {
		if err := judgeRoundsOK(s.rounds); err != nil {
			return "", err
		}
		rounds = s.rounds
	}
	key := cur.client.Key
	if s.setKey {
		key = strings.TrimSpace(s.key)
	}
	answered, err := judgeProbe(&systemone.Client{Endpoint: endpoint, Model: modelID, Key: key})
	if err != nil {
		return "", err
	}
	if key != cur.client.Key {
		if err := j.storeKey(key, s.surface); err != nil {
			return "", err
		}
	}
	next := &config.Judge{Enabled: s.on, Kind: kind, Endpoint: endpoint, Model: modelID, Rounds: rounds}
	if next.Rounds == judgeDefaultRounds {
		next.Rounds = 0
	}
	j.state.Store(judgeStateFrom(next, key))
	if err := persistLaunchConfig(j.cfgDir, nil, func(lc *launchConfig) { lc.Judge = next }); err != nil {
		if key != cur.client.Key {
			_ = j.storeKey(cur.client.Key, s.surface)
		}
		j.state.Store(cur)
		return "", fmt.Errorf("judge: nothing changed, config.json couldn't be saved: %w", err)
	}
	return j.Status() + answered, nil
}

func judgeRoundsOK(n int) error {
	if n < 1 || n > config.JudgeMaxRounds {
		return fmt.Errorf("rounds must be between 1 and %d", config.JudgeMaxRounds)
	}
	return nil
}

func (j *judgeLoop) storeKey(key, surface string) error {
	key = strings.TrimSpace(key)
	creds, err := loadCredentials(j.cfgDir)
	if err != nil {
		return err
	}
	if key == "" {
		delete(creds.Secrets, judgeCredID)
	} else {
		creds.Set(judgeCredID, key)
	}
	if err := saveCredentials(j.cfgDir, creds, surface); err != nil {
		return err
	}
	cur := j.state.Load()
	next := *cur
	client := *cur.client
	client.Key = key
	next.client = &client
	j.state.Store(&next)
	return nil
}

func (j *judgeLoop) Rounds(n int) (string, error) {
	if err := judgeRoundsOK(n); err != nil {
		return "", err
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	cur := j.state.Load()
	next := *cur
	next.rounds = n
	j.state.Store(&next)
	saved := n
	if saved == judgeDefaultRounds {
		saved = 0
	}
	err := persistLaunchConfig(j.cfgDir, nil, func(lc *launchConfig) {
		if lc.Judge == nil {
			lc.Judge = &config.Judge{Kind: cur.kind}
		}
		lc.Judge.Rounds = saved
	})
	if err != nil {
		return "", errNotSaved(j.Status(), err)
	}
	return fmt.Sprintf("judge: up to %d rounds per answer", n), nil
}

func judgeProbe(c *systemone.Client) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), judgeProbeTimeout)
	defer cancel()
	start := time.Now()
	if _, _, err := c.Decide(ctx, "User: hello", judgeTriageQs); err != nil {
		return "", fmt.Errorf("%s at %s didn't answer: %v", c.Model, c.Endpoint, err)
	}
	return fmt.Sprintf(" (answered in %.1fs)", time.Since(start).Seconds()), nil
}

type judgeSettings struct {
	on             bool
	kind, endpoint string
	model          string
	rounds         int
	hasKey         bool
}

func (j *judgeLoop) Settings() judgeSettings {
	s := j.state.Load()
	return judgeSettings{on: s.on, kind: s.kind, endpoint: s.client.Endpoint, model: s.client.Model, rounds: s.rounds, hasKey: s.client.Key != ""}
}

func (j *judgeLoop) On() (bool, string) {
	s := j.state.Load()
	return s.on, s.client.Model + " (" + s.kind + ")"
}

func (j *judgeLoop) Set(on bool) (string, error) {
	if on {
		if ep, _ := j.Saved(); ep == "" {
			return "", fmt.Errorf("the judge has no server yet: /judge use clef sets one up")
		}
	}
	return j.store(on, "", "")
}

func (j *judgeLoop) store(on bool, endpoint, modelID string) (string, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	cur := j.state.Load()
	if endpoint == "" {
		endpoint = cur.client.Endpoint
	}
	if modelID == "" {
		modelID = cur.client.Model
	}
	answered := ""
	if on {
		if u, err := url.Parse(endpoint); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return "", fmt.Errorf("the judge needs a System One server's address, like http://host:30000")
		}
		a, err := judgeProbe(&systemone.Client{Endpoint: endpoint, Model: modelID, Key: cur.client.Key})
		if err != nil {
			return "", fmt.Errorf("%v (judge left %s)", err, onOff(cur.on))
		}
		answered = a
	}
	next := &config.Judge{Enabled: on, Kind: cur.kind, Endpoint: endpoint, Model: modelID, Rounds: cur.rounds}
	if next.Rounds == judgeDefaultRounds {
		next.Rounds = 0
	}
	j.state.Store(judgeStateFrom(next, cur.client.Key))
	err := persistLaunchConfig(j.cfgDir, nil, func(lc *launchConfig) { lc.Judge = next })
	if err != nil {
		return "", errNotSaved(j.Status(), err)
	}
	return j.Status() + answered, nil
}

func onOff(b bool) string {
	if b {
		return "on"
	}
	return "off"
}

func containsStr(xs []string, s string) bool {
	for _, x := range xs {
		if x == s {
			return true
		}
	}
	return false
}

func cut(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8RuneStart(s[n]) {
		n--
	}
	return s[:n] + "…"
}

func utf8RuneStart(b byte) bool { return b&0xC0 != 0x80 }
