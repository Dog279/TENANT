// Package claudecode implements Tenant's model.LLM interface by spawning the
// Claude Code CLI (`claude -p --output-format json`) as a subprocess. This is
// the SUBSCRIPTION path: the spawned CLI authenticates with the operator's
// logged-in Claude Code install (Max/Pro plan), not an API key — which is why
// the child environment is scrubbed of ANTHROPIC_API_KEY / ANTHROPIC_AUTH_TOKEN
// / ANTHROPIC_BASE_URL before exec. A stray key or a GLM base-url override in
// the parent env would silently re-bill every call to the wrong place.
//
// Spawning the real binary (rather than borrowing its OAuth token for direct
// API calls) is the sanctioned automation surface for subscription plans; the
// weekly usage cap is the enforcement boundary. Two guards keep the daemon
// from eating the operator's interactive allowance:
//
//   - a local rolling-7-day token ledger (TENANT_CLAUDECODE_WEEKLY_BUDGET)
//     that trips ErrInsufficientBalance BEFORE spawning once exceeded, and
//   - CLI limit errors ("usage limit reached", 5-hour window / weekly cap)
//     classified as ErrRateLimited — both of which the FallbackLLM chain
//     (TEN-246) treats as failover triggers, so a capped subscription degrades
//     to the next configured provider instead of erroring the turn.
//
// Tool support: Claude Code has no wire-level tool_calls field in -p mode, so
// tools ride the toolfmt text path — the profile's ToolFormat adapter renders
// ToolSpecs into the system prompt and parses structured calls back out of
// the result text (the "backends WITHOUT native tool-call support" case
// toolfmt was designed for). Claude follows the qwen/hermes XML format
// reliably, so claudecode profiles default to ToolFormat "qwen".
//
// The CLI is only the way to the model, so it starts with nothing of its own
// (TEN-692, cliArgs): no built-in tools, none of the operator's MCP servers,
// settings, hooks or skills, no saved session, a new empty folder to run in,
// and Tenant's system prompt in place of Claude Code's. With its own tools in
// reach the model called those instead of Tenant's, outside the approval
// broker, the sandbox and the logs, and every call carried the operator's
// whole Claude Code setup. The one exception is a request with images: the
// transcript can only name the files, so that call's images are copied into
// its working folder and the call gets the Read tool, which reaches no other
// folder.
package claudecode

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"tenant/internal/logs/capture"
	"tenant/internal/model"
	"tenant/internal/model/toolfmt"
)

// AutoEndpoint is the sentinel Profile.Endpoint meaning "discover the claude
// binary automatically" (PATH, then the desktop-app managed install, then the
// native installer location). A non-sentinel endpoint is treated as an
// explicit binary path. Operators can also force a path with TENANT_CLAUDE_BIN
// (wins over discovery, loses to an explicit non-sentinel Endpoint).
const AutoEndpoint = "claudecode://auto"

// defaultTimeout bounds a single escalation call when the caller supplied no
// deadline. Frontier reasoning turns legitimately run minutes; a hung CLI
// (network stall, update prompt) must not wedge the daemon forever.
const defaultTimeout = 15 * time.Minute

// budgetEnv names the rolling-7-day token budget for this backend. 0/unset =
// unlimited (the CLI's own plan limits are then the only guard).
const budgetEnv = "TENANT_CLAUDECODE_WEEKLY_BUDGET"

// extraArgsEnv appends operator-supplied flags to every spawn (split on
// spaces — no quoting support; for anything complex, wrap the binary).
const extraArgsEnv = "TENANT_CLAUDECODE_ARGS"

// binEnv overrides binary discovery.
const binEnv = "TENANT_CLAUDE_BIN"

// Backend implements model.LLM over the claude CLI.
type Backend struct {
	profile model.Profile
	log     *slog.Logger

	binOnce sync.Once
	bin     string
	binErr  error

	ledger *ledger
}

// New constructs a Backend. Signature matches model.BackendFactory. No API
// key is required — a missing/logged-out CLI surfaces as a classified error
// on first call (fail-at-call, like an unreachable vLLM endpoint, so the
// resilient TUI launch path still opens).
func New(_ context.Context, p model.Profile, log *slog.Logger) (any, error) {
	if log == nil {
		log = slog.Default()
	}
	return &Backend{
		profile: p,
		log:     log,
		ledger:  openLedger(),
	}, nil
}

// ----- LLM.Generate -----

func (b *Backend) Generate(ctx context.Context, req model.GenerateRequest) (*model.GenerateResponse, error) {
	if b.ledger.overBudget() {
		return nil, fmt.Errorf("%w: claudecode weekly token budget exhausted (%s=%d, spent≈%d in the last 7d)",
			model.ErrInsufficientBalance, budgetEnv, b.ledger.budget, b.ledger.spent())
	}
	bin, err := b.resolveBin()
	if err != nil {
		return nil, err
	}

	adapter := toolfmt.AdapterFor(b.profile.ToolFormat)
	// A folder of this call's own: the CLI runs in it and reads the system
	// prompt from it, and nothing of it outlives the call.
	scratch, err := os.MkdirTemp("", "tenant-claude-")
	if err != nil {
		return nil, fmt.Errorf("%w: claude -p: %v", model.ErrInternal, err)
	}
	defer dropScratch(scratch)
	args, workdir, prompt, err := b.callSetup(req, adapter, scratch)
	if err != nil {
		return nil, err
	}

	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, defaultTimeout)
		defer cancel()
	}

	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Dir = workdir
	cmd.Stdin = strings.NewReader(prompt)
	cmd.Env = scrubbedEnv(os.Environ())
	var stdout, stderr strings.Builder
	cmd.Stdout = &stdout
	if f := model.InnerTools(ctx); f != nil {
		cmd.Stdout = io.MultiWriter(&stdout, &lineWriter{fn: func(l []byte) { reportInnerTools(l, f) }})
	}
	// Its stderr classifies a failure, and is filed in the model log with its
	// start and exit, failed or not (logging v2 §8.4).
	child := capture.New(ctx, "model", "child", "claude")
	cmd.Stderr = io.MultiWriter(&stderr, child)

	start := time.Now()
	runErr := child.Run(cmd)
	if runErr != nil {
		if ctx.Err() != nil {
			return nil, fmt.Errorf("%w: claude -p: %v", model.ErrCancelled, ctx.Err())
		}
		if errors.Is(runErr, exec.ErrNotFound) {
			return nil, fmt.Errorf("%w: claude binary vanished at %s", model.ErrEndpointDown, bin)
		}
		return nil, classifyCLIFailure(stderr.String(), stdout.String())
	}

	res, err := parseResult(stdout.String())
	if err != nil {
		return nil, err
	}
	if res.IsError && strings.TrimSpace(res.Result) == "" {
		return nil, fmt.Errorf("%w: claude -p reported %s with no result text", model.ErrInternal, res.Subtype)
	}

	b.ledger.add(res.Usage.InputTokens + res.Usage.CacheCreationInputTokens + res.Usage.OutputTokens)
	b.log.Debug("claudecode call complete",
		"model", b.profile.Model, "session", res.SessionID,
		"turns", res.NumTurns, "dur", time.Since(start).Round(time.Millisecond),
		"in", res.Usage.InputTokens, "out", res.Usage.OutputTokens,
		"cache_read", res.Usage.CacheReadInputTokens, "cost_usd", res.TotalCostUSD)

	return buildResponse(res, adapter, req.Tools)
}

// dropScratch removes a call's folder. One left behind holds that call's
// system prompt, so a failure is said.
func dropScratch(dir string) {
	if err := os.RemoveAll(dir); err != nil {
		model.ScratchNotRemoved.Log(context.Background(), "path", dir, "err", err)
	}
}

// callSetup makes one call's working folder under scratch, copies the
// request's images into it, and returns the command line, that folder and
// the transcript for the CLI's stdin.
func (b *Backend) callSetup(req model.GenerateRequest, adapter toolfmt.Adapter, scratch string) (args []string, workdir, prompt string, err error) {
	workdir = filepath.Join(scratch, "work")
	if err := os.Mkdir(workdir, 0o700); err != nil {
		return nil, "", "", fmt.Errorf("%w: claude -p: %v", model.ErrInternal, err)
	}
	req.Messages = copyImages(req.Messages, workdir)
	system, prompt, err := buildPrompt(req, adapter)
	if err != nil {
		return nil, "", "", fmt.Errorf("%w: build prompt: %v", model.ErrInternal, err)
	}
	args, err = cliArgs(b.profile, scratch, system, model.HasImages(req.Messages), extraArgs(b.log))
	if err != nil {
		return nil, "", "", fmt.Errorf("%w: claude -p: %v", model.ErrInternal, err)
	}
	return args, workdir, prompt, nil
}

// cliArgs is one call's command line. The CLI starts with nothing of its own
// (TEN-692): no built-in tools, none of the operator's MCP servers, settings,
// hooks or skills, no saved session, and Tenant's system prompt, written under
// scratch, in place of Claude Code's. With images, the CLI gets its Read tool
// and no folder beyond its working one, which holds this call's copies of
// them (copyImages). extra (TENANT_CLAUDECODE_ARGS) comes last, so it can
// undo any of this.
func cliArgs(p model.Profile, scratch, system string, images bool, extra []string) ([]string, error) {
	// stream-json (needs --verbose in -p mode) reports the CLI's own tool calls
	// as they happen; its last line is the same result envelope json mode prints.
	args := []string{"-p", "--output-format", "stream-json", "--verbose",
		"--strict-mcp-config", "--setting-sources", "", "--disable-slash-commands", "--no-session-persistence"}
	tools := "" // none
	if images {
		tools = "Read"
	}
	args = append(args, "--tools", tools)
	if p.Model != "" {
		args = append(args, "--model", p.Model)
	}
	// Native CLI effort flag (low|medium|high|xhigh|max). "" = CLI default;
	// set per-provider via /reasoning, same operator surface as Fugu.
	if p.ReasoningEffort != "" {
		args = append(args, "--effort", p.ReasoningEffort)
	}
	if system != "" {
		// A file, not an argument: the tool schemas of a full mux pass
		// Windows' ~32K command-line cap. Outside the working folder, so
		// Read never reaches it.
		f := filepath.Join(scratch, "system.txt")
		if err := os.WriteFile(f, []byte(system), 0o600); err != nil {
			return nil, err
		}
		args = append(args, "--system-prompt-file", f)
	}
	return append(args, extra...), nil
}

// extraArgsLogged says the operator's extra arguments once per process.
var extraArgsLogged sync.Once

// extraArgs is TENANT_CLAUDECODE_ARGS split on spaces. They come last on the
// command line and can undo the limits cliArgs sets (--tools default), so
// their use is said once, naming the flags and never a value.
func extraArgs(log *slog.Logger) []string {
	extra := strings.Fields(os.Getenv(extraArgsEnv))
	var flags []string
	for _, a := range extra {
		if strings.HasPrefix(a, "-") {
			flags = append(flags, strings.SplitN(a, "=", 2)[0])
		}
	}
	if len(extra) > 0 {
		extraArgsLogged.Do(func() {
			log.Info("claudecode: extra CLI arguments in use", "env", extraArgsEnv, "flags", strings.Join(flags, " "))
		})
	}
	return extra
}

// copyImages copies each image in msgs into dir, the CLI's working folder, as
// image-N with the image's extension, and returns msgs naming those copies by
// that name: the CLI's Read tool then reaches this call's images and nothing
// else in the attachments folder. The copy is made here, so a relative path
// resolves from Tenant's working folder. An image that cannot be read becomes
// a note that the file is gone, as in the other backends, and the call goes on.
//
// ponytail: every image in the transcript is copied on every call; hardlink
// or cache the copies if this shows up in a profile.
func copyImages(msgs []model.Message, dir string) []model.Message {
	if !model.HasImages(msgs) {
		return msgs
	}
	out := slices.Clone(msgs)
	n := 0
	for i, m := range out {
		var kept, gone []model.Image
		for _, img := range m.Images {
			n++
			name := fmt.Sprintf("image-%d%s", n, filepath.Ext(img.Path))
			data, err := os.ReadFile(img.Path)
			if err == nil {
				err = os.WriteFile(filepath.Join(dir, name), data, 0o600)
			}
			if err != nil {
				gone = append(gone, img)
				continue
			}
			img.Path = name
			kept = append(kept, img)
		}
		out[i].Images = kept
		out[i].Content = model.WithNotes(m.Content, gone, model.ReasonFileGone)
	}
	return out
}

// GenerateStream satisfies the interface with a buffered single-shot: the
// full result is computed, then replayed as chunks. Real incremental
// streaming (--output-format stream-json) is a follow-up; the fallback
// decorator's "fail over only before first token" rule is preserved either
// way, since any failure here happens before a chunk is emitted.
func (b *Backend) GenerateStream(ctx context.Context, req model.GenerateRequest) (<-chan model.StreamChunk, error) {
	resp, err := b.Generate(ctx, req)
	if err != nil {
		return nil, err
	}
	ch := make(chan model.StreamChunk, len(resp.ToolCalls)+2)
	if resp.Text != "" {
		ch <- model.StreamChunk{Delta: resp.Text}
	}
	for i := range resp.ToolCalls {
		tc := resp.ToolCalls[i]
		ch <- model.StreamChunk{ToolCallDelta: &tc}
	}
	ch <- model.StreamChunk{FinishReason: resp.FinishReason, Usage: &resp.Usage}
	close(ch)
	return ch, nil
}

// TokenCount estimates via chars/4, same as the anthropic backend: there is
// no local tokenize endpoint, and the budgeting layer only needs stability.
func (b *Backend) TokenCount(_ context.Context, text string) (int, error) {
	n := len(text) / 4
	if n == 0 && len(text) > 0 {
		return 1, nil
	}
	return n, nil
}

// ----- prompt construction -----

// buildPrompt splits req into (system, stdin transcript). System messages and
// the toolfmt fragment go to system; the conversation flattens into a
// role-tagged transcript because `claude -p` accepts exactly one user prompt.
func buildPrompt(req model.GenerateRequest, adapter toolfmt.Adapter) (system, prompt string, err error) {
	// The CLI takes a text transcript, so images become notes naming the
	// call's copy of the file; the CLI's Read tool, given for such a call
	// only, opens it (TEN-493, copyImages, cliArgs).
	req.Messages = model.StripImages(req.Messages, model.ReasonNoPreview)
	var sys strings.Builder
	for _, m := range req.Messages {
		if m.Role == "system" && m.Content != "" {
			if sys.Len() > 0 {
				sys.WriteString("\n\n")
			}
			sys.WriteString(m.Content)
		}
	}
	if len(req.Tools) > 0 {
		frag, ferr := adapter.FormatToolPrompt(req.Tools)
		if ferr != nil {
			return "", "", ferr
		}
		if frag != "" {
			if sys.Len() > 0 {
				sys.WriteString("\n\n")
			}
			sys.WriteString(frag)
		}
	}

	var tr strings.Builder
	for _, m := range req.Messages {
		switch m.Role {
		case "system":
			continue
		case "tool":
			fmt.Fprintf(&tr, "[tool result for %s]\n%s\n\n", m.ToolCallID, m.Content)
		case "assistant":
			if m.Content != "" {
				fmt.Fprintf(&tr, "[assistant]\n%s\n\n", m.Content)
			}
			for _, tc := range m.ToolCalls {
				fmt.Fprintf(&tr, "[assistant tool call %s]\n%s\n\n", tc.ID, pastCall(adapter, tc))
			}
		default: // user
			if m.Content != "" {
				fmt.Fprintf(&tr, "[user]\n%s\n\n", m.Content)
			}
		}
	}
	p := strings.TrimSpace(tr.String())
	if p == "" {
		p = "(no prompt)"
	}
	return sys.String(), p, nil
}

// ----- result parsing -----

// cliResult is the --output-format json envelope emitted by `claude -p`.
type cliResult struct {
	Type         string  `json:"type"`
	Subtype      string  `json:"subtype"`
	IsError      bool    `json:"is_error"`
	Result       string  `json:"result"`
	SessionID    string  `json:"session_id"`
	NumTurns     int     `json:"num_turns"`
	DurationMS   int64   `json:"duration_ms"`
	TotalCostUSD float64 `json:"total_cost_usd"`
	Usage        struct {
		InputTokens              int `json:"input_tokens"`
		OutputTokens             int `json:"output_tokens"`
		CacheCreationInputTokens int `json:"cache_creation_input_tokens"`
		CacheReadInputTokens     int `json:"cache_read_input_tokens"`
	} `json:"usage"`
}

// parseResult decodes the CLI's JSON envelope: the stream-json "result" line,
// else (json mode) the whole output, tolerating non-JSON noise (deprecation
// warnings, update notices) before the object.
func parseResult(stdout string) (*cliResult, error) {
	lines := strings.Split(strings.TrimSpace(stdout), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		var res cliResult
		if json.Unmarshal([]byte(lines[i]), &res) == nil && res.Type == "result" {
			return &res, nil
		}
	}
	s := strings.TrimSpace(stdout)
	if i := strings.Index(s, "{"); i > 0 {
		s = s[i:]
	}
	var res cliResult
	if err := json.Unmarshal([]byte(s), &res); err != nil {
		snippet := s
		if len(snippet) > 512 {
			snippet = snippet[:512]
		}
		return nil, fmt.Errorf("%w: claude -p output was not the expected JSON envelope: %v (got: %s)",
			model.ErrInternal, err, snippet)
	}
	return &res, nil
}

// buildResponse maps a parsed CLI result onto the model contract, running the
// toolfmt safety-net parse so text-format tool calls become structured calls.
func buildResponse(res *cliResult, adapter toolfmt.Adapter, tools []model.ToolSpec) (*model.GenerateResponse, error) {
	out := &model.GenerateResponse{
		FinishReason: "stop",
		Usage: model.Usage{
			PromptTokens:     res.Usage.InputTokens + res.Usage.CacheReadInputTokens + res.Usage.CacheCreationInputTokens,
			CompletionTokens: res.Usage.OutputTokens,
		},
	}
	out.Usage.TotalTokens = out.Usage.PromptTokens + out.Usage.CompletionTokens

	raw := res.Result
	calls, err := adapter.ParseToolCalls(raw)
	switch {
	case err != nil:
		// A malformed tool block degrades to plain text rather than failing
		// the turn — same posture as the vllm safety net.
		calls = nil
	case len(calls) == 0 && len(tools) > 0:
		// Claude's own form, when it slips out of the format asked for.
		calls, raw = parseInvokeCalls(raw, tools)
	}
	if len(calls) > 0 {
		out.ToolCalls = calls
		out.FinishReason = "tool_calls"
		raw = adapter.StripToolCalls(raw)
	}
	out.Text = strings.TrimSpace(adapter.CleanText(raw))
	return out, nil
}

// A tool call in Claude's own form, which the model now and then writes in
// place of the format it was asked for, most often some calls into a chain
// (TEN-693):
//
//	<invoke name="os_read_file">
//	<parameter name="path">/tmp/trail/birch.txt</parameter>
//	</invoke>
//
// The tags may carry a namespace prefix, a name may be in single quotes, and a
// <function_calls> pair may wrap the calls. A value may itself hold these
// tags: it runs to the </parameter> that the next <parameter or the
// </invoke> follows (scanInvoke).
var (
	invokeOpenRE  = regexp.MustCompile(`<(?:\w+:)?invoke name=(?:"([^"]*)"|'([^']*)')>`)
	invokeCloseRE = regexp.MustCompile(`^\s*</(?:\w+:)?invoke>`)
	paramOpenRE   = regexp.MustCompile(`^\s*<(?:\w+:)?parameter name=(?:"([^"]*)"|'([^']*)')>`)
	paramCloseRE  = regexp.MustCompile(`</(?:\w+:)?parameter>`)
	paramNextRE   = regexp.MustCompile(`^\s*(?:<(?:\w+:)?parameter name=|</(?:\w+:)?invoke>)`)
	invokeWrapRE  = regexp.MustCompile(`</?(?:\w+:)?function_calls>`)
)

// parseInvokeCalls reads the calls text makes in Claude's own form and returns
// them with the text that is left. Only a call to one of tools counts: any
// other block is prose about calls and stays where it is. A parameter whose
// schema allows a string is taken as written; any other is JSON when it
// parses as JSON (a number, true, a list), else a string.
func parseInvokeCalls(text string, tools []model.ToolSpec) (calls []model.ToolCall, rest string) {
	strs := map[string]map[string]bool{}
	for _, t := range tools {
		strs[t.Name] = stringParams(t.Parameters)
	}
	var out strings.Builder
	for {
		loc := invokeOpenRE.FindStringIndex(text)
		if loc == nil {
			break
		}
		name, params, n := scanInvoke(text[loc[0]:])
		isString, offered := strs[name]
		switch {
		case n == 0: // not a whole call: the tag is text
			n = loc[1] - loc[0]
			out.WriteString(text[:loc[1]])
		case !offered:
			out.WriteString(text[:loc[0]+n])
		default:
			out.WriteString(text[:loc[0]])
			calls = append(calls, invokeCall(len(calls), name, params, isString))
		}
		text = text[loc[0]+n:]
	}
	out.WriteString(text)
	rest = out.String()
	if len(calls) > 0 {
		rest = invokeWrapRE.ReplaceAllString(rest, "")
	}
	return calls, rest
}

// invokeParam is one <parameter> of a call in Claude's own form.
type invokeParam struct{ name, value string }

// scanInvoke reads the call s opens with: its name, its parameters, and how
// long it is, 0 when s does not hold a whole call.
func scanInvoke(s string) (name string, params []invokeParam, n int) {
	m := invokeOpenRE.FindStringSubmatchIndex(s)
	if m == nil || m[0] != 0 {
		return "", nil, 0
	}
	name, i := tagName(s, m), m[1]
	for {
		if c := invokeCloseRE.FindStringIndex(s[i:]); c != nil {
			return name, params, i + c[1]
		}
		p := paramOpenRE.FindStringSubmatchIndex(s[i:])
		if p == nil {
			return "", nil, 0
		}
		pname := tagName(s[i:], p)
		i += p[1]
		end, next := paramEnd(s[i:])
		if end < 0 {
			return "", nil, 0
		}
		params = append(params, invokeParam{pname, s[i : i+end]})
		i += next
	}
}

// paramEnd finds where a parameter's value in s ends: at the first
// </parameter> that another <parameter or the </invoke> follows. It returns
// the value's length and where the closing tag ends, or -1, -1.
func paramEnd(s string) (end, next int) {
	for off := 0; ; {
		c := paramCloseRE.FindStringIndex(s[off:])
		if c == nil {
			return -1, -1
		}
		if paramNextRE.MatchString(s[off+c[1]:]) {
			return off + c[0], off + c[1]
		}
		off += c[1]
	}
}

// tagName is the name attribute a tag match m in s carries, in double or
// single quotes.
func tagName(s string, m []int) string {
	if m[2] >= 0 {
		return s[m[2]:m[3]]
	}
	return s[m[4]:m[5]]
}

// invokeCall is call number i to name with params: a parameter isString
// marks is a string as written, any other is JSON when it parses as JSON.
func invokeCall(i int, name string, params []invokeParam, isString map[string]bool) model.ToolCall {
	args := map[string]json.RawMessage{}
	for _, p := range params {
		if v := strings.TrimSpace(p.value); !isString[p.name] && json.Valid([]byte(v)) {
			args[p.name] = json.RawMessage(v)
			continue
		}
		quoted, _ := json.Marshal(p.value)
		args[p.name] = quoted
	}
	argsJSON, _ := json.Marshal(args)
	return model.ToolCall{ID: fmt.Sprintf("call_%d", i), Name: name, Arguments: argsJSON}
}

// paramSchema is as much of a parameter's JSON schema as says whether it
// allows a string.
type paramSchema struct {
	Type  any           `json:"type"`
	AnyOf []paramSchema `json:"anyOf"`
	OneOf []paramSchema `json:"oneOf"`
}

// allowsString reports whether s allows a string: "string", a list of types
// with "string" in it, or an anyOf / oneOf branch that allows one.
func (s paramSchema) allowsString() bool {
	switch t := s.Type.(type) {
	case string:
		if t == "string" {
			return true
		}
	case []any:
		if slices.Contains(t, any("string")) {
			return true
		}
	}
	return slices.ContainsFunc(s.AnyOf, paramSchema.allowsString) || slices.ContainsFunc(s.OneOf, paramSchema.allowsString)
}

// stringParams reports, per parameter of a tool's JSON schema, whether its
// schema allows a string.
func stringParams(schema json.RawMessage) map[string]bool {
	var s struct {
		Properties map[string]paramSchema `json:"properties"`
	}
	_ = json.Unmarshal(schema, &s) // no schema, or an odd one: no parameter is a string
	out := make(map[string]bool, len(s.Properties))
	for name, p := range s.Properties {
		out[name] = p.allowsString()
	}
	return out
}

// pastCall writes a call the model made earlier in the form its next call is
// asked for, so the transcript shows that form and not another (TEN-693). A
// format with no text form of its own keeps name(args).
func pastCall(adapter toolfmt.Adapter, tc model.ToolCall) string {
	args := tc.Arguments
	if !json.Valid(args) { // none, or not JSON: no broken example in the transcript
		args = json.RawMessage(`{}`)
	}
	if adapter.Name() != "qwen" {
		return tc.Name + "(" + string(args) + ")"
	}
	name, _ := json.Marshal(tc.Name)
	return fmt.Sprintf("<tool_call>\n{\"name\": %s, \"arguments\": %s}\n</tool_call>", name, args)
}

// ----- inner tool reporting -----

// lineWriter hands each complete line written to it to fn.
type lineWriter struct {
	buf []byte
	fn  func([]byte)
}

func (w *lineWriter) Write(p []byte) (int, error) {
	w.buf = append(w.buf, p...)
	for {
		i := strings.IndexByte(string(w.buf), '\n')
		if i < 0 {
			return len(p), nil
		}
		w.fn(w.buf[:i])
		w.buf = w.buf[i+1:]
	}
}

// reportInnerTools passes one stream-json line's tool_use / tool_result
// blocks (the CLI's built-in tools, run inside claude -p) to f.
func reportInnerTools(line []byte, f model.InnerToolFunc) {
	var ev struct {
		Type    string `json:"type"`
		Message struct {
			Content []struct {
				Type      string          `json:"type"`
				ID        string          `json:"id"`
				Name      string          `json:"name"`
				Input     json.RawMessage `json:"input"`
				ToolUseID string          `json:"tool_use_id"`
				Content   json.RawMessage `json:"content"`
				IsError   bool            `json:"is_error"`
			} `json:"content"`
		} `json:"message"`
	}
	if json.Unmarshal(line, &ev) != nil || (ev.Type != "assistant" && ev.Type != "user") {
		return
	}
	for _, c := range ev.Message.Content {
		switch c.Type {
		case "tool_use":
			f(c.ID, c.Name, string(c.Input), false, "", false)
		case "tool_result":
			var text string
			if json.Unmarshal(c.Content, &text) != nil { // a block array, not a string
				text = string(c.Content)
			}
			f(c.ToolUseID, "", "", true, text, c.IsError)
		}
	}
}

// ----- failure classification -----

// classifyCLIFailure maps a nonzero exit onto Tenant's error taxonomy so the
// FallbackLLM chain does the right thing: plan limits fail over (and cool
// down), auth problems surface as actionable config errors, everything else
// is ErrInternal with the stderr snippet.
func classifyCLIFailure(stderr, stdout string) error {
	msg := strings.TrimSpace(stderr)
	if msg == "" {
		msg = strings.TrimSpace(stdout)
		// stream-json opens with an init line longer than the snippet; the
		// reason ("the selected model may not exist") is the last line's result.
		if res, err := parseResult(msg); err == nil && strings.TrimSpace(res.Result) != "" {
			msg = strings.TrimSpace(res.Result)
		}
	}
	snippet := msg
	if len(snippet) > 512 {
		snippet = snippet[:512]
	}
	lower := strings.ToLower(msg)
	switch {
	case containsAny(lower,
		"usage limit", "rate limit", "hit your limit", "limit reached",
		"weekly limit", "5-hour", "out of extra usage", "try again at"):
		return fmt.Errorf("%w: claude subscription limit: %s", model.ErrRateLimited, snippet)
	case containsAny(lower,
		"credit balance", "billing", "payment", "out of credits", "insufficient"):
		return fmt.Errorf("%w: %s", model.ErrInsufficientBalance, snippet)
	case containsAny(lower,
		"not logged in", "please log in", "please run /login", "authenticate",
		"oauth", "invalid api key", "login required"):
		return fmt.Errorf("%w: claude CLI is not authenticated — run `claude` interactively and log in (details: %s)",
			model.ErrInvalidRequest, snippet)
	default:
		return fmt.Errorf("%w: claude -p failed: %s", model.ErrInternal, snippet)
	}
}

func containsAny(s string, subs ...string) bool {
	for _, sub := range subs {
		if strings.Contains(s, sub) {
			return true
		}
	}
	return false
}

// ----- environment scrubbing -----

// scrubbedEnv drops every variable that could re-route or re-bill the spawned
// CLI away from the operator's subscription login: API keys (would bill
// metered), auth tokens, base-url overrides (the GLM-in-claude-code trick
// must never leak into the escalation path), and provider-routing toggles.
// CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC is added so a daemon spawn never
// blocks on update checks.
func scrubbedEnv(env []string) []string {
	drop := []string{
		"ANTHROPIC_API_KEY=", "ANTHROPIC_AUTH_TOKEN=", "ANTHROPIC_BASE_URL=",
		"ANTHROPIC_MODEL=", "ANTHROPIC_SMALL_FAST_MODEL=",
		"CLAUDE_CODE_USE_BEDROCK=", "CLAUDE_CODE_USE_VERTEX=",
	}
	out := make([]string, 0, len(env)+1)
outer:
	for _, kv := range env {
		for _, d := range drop {
			if strings.HasPrefix(kv, d) {
				continue outer
			}
		}
		out = append(out, kv)
	}
	return append(out, "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1")
}

// ----- binary discovery -----

func (b *Backend) resolveBin() (string, error) {
	b.binOnce.Do(func() {
		b.bin, b.binErr = discoverBinary(b.profile.Endpoint)
		if b.binErr == nil {
			b.log.Info("claudecode backend using binary", "path", b.bin)
		}
	})
	return b.bin, b.binErr
}

// DiscoverBinary resolves the claude executable exactly as the backend will
// at call time. Exported so cmd/tenant's add-provider flow can probe at
// configuration time and tell the operator immediately whether the CLI is
// installed, instead of deferring the failure to the first escalation.
func DiscoverBinary(endpoint string) (string, error) { return discoverBinary(endpoint) }

// discoverBinary resolves the claude executable. Precedence: explicit
// (non-sentinel) Profile.Endpoint > TENANT_CLAUDE_BIN > PATH > the desktop
// app's managed install (%APPDATA%\Claude\claude-code\<newest>\claude.exe) >
// the native installer (~/.local/bin). Everything is stat-checked so a stale
// config fails with an actionable ErrEndpointDown, not a spawn error later.
func discoverBinary(endpoint string) (string, error) {
	if endpoint != "" && endpoint != AutoEndpoint && !strings.Contains(endpoint, "://") {
		if fileExists(endpoint) {
			return endpoint, nil
		}
		return "", fmt.Errorf("%w: no claude binary at configured path %s", model.ErrEndpointDown, endpoint)
	}
	if p := os.Getenv(binEnv); p != "" {
		if fileExists(p) {
			return p, nil
		}
		return "", fmt.Errorf("%w: %s=%s does not exist", model.ErrEndpointDown, binEnv, p)
	}
	if p, err := exec.LookPath("claude"); err == nil {
		return p, nil
	}
	if p := newestManagedInstall(); p != "" {
		return p, nil
	}
	home, _ := os.UserHomeDir()
	if home != "" {
		p := filepath.Join(home, ".local", "bin", exeName("claude"))
		if fileExists(p) {
			return p, nil
		}
	}
	return "", fmt.Errorf("%w: claude CLI not found (PATH, %%APPDATA%%\\Claude\\claude-code, ~/.local/bin) — install Claude Code or set %s",
		model.ErrEndpointDown, binEnv)
}

// newestManagedInstall finds the desktop app's per-version CLI install and
// returns the highest version's claude.exe ("" when absent). The directory
// is version-named (e.g. 2.1.221) and changes on every app update, which is
// why this is discovery, not config.
func newestManagedInstall() string {
	if runtime.GOOS != "windows" {
		return ""
	}
	appdata := os.Getenv("APPDATA")
	if appdata == "" {
		return ""
	}
	root := filepath.Join(appdata, "Claude", "claude-code")
	entries, err := os.ReadDir(root)
	if err != nil {
		return ""
	}
	var versions []string
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		if fileExists(filepath.Join(root, e.Name(), "claude.exe")) {
			versions = append(versions, e.Name())
		}
	}
	if len(versions) == 0 {
		return ""
	}
	sort.Slice(versions, func(i, j int) bool { return versionLess(versions[j], versions[i]) })
	return filepath.Join(root, versions[0], "claude.exe")
}

// versionLess compares dotted numeric versions ("2.1.221" < "2.1.1000");
// non-numeric segments fall back to string compare.
func versionLess(a, b string) bool {
	as, bs := strings.Split(a, "."), strings.Split(b, ".")
	for i := 0; i < len(as) || i < len(bs); i++ {
		var av, bv string
		if i < len(as) {
			av = as[i]
		}
		if i < len(bs) {
			bv = bs[i]
		}
		ai, aerr := strconv.Atoi(av)
		bi, berr := strconv.Atoi(bv)
		if aerr == nil && berr == nil {
			if ai != bi {
				return ai < bi
			}
			continue
		}
		if av != bv {
			return av < bv
		}
	}
	return false
}

func exeName(base string) string {
	if runtime.GOOS == "windows" {
		return base + ".exe"
	}
	return base
}

func fileExists(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && !fi.IsDir()
}
