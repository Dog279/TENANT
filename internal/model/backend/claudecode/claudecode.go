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

const AutoEndpoint = "claudecode://auto"

const defaultTimeout = 15 * time.Minute

const budgetEnv = "TENANT_CLAUDECODE_WEEKLY_BUDGET"

const extraArgsEnv = "TENANT_CLAUDECODE_ARGS"

const binEnv = "TENANT_CLAUDE_BIN"

type Backend struct {
	profile model.Profile
	log     *slog.Logger

	binOnce sync.Once
	bin     string
	binErr  error

	ledger *ledger

	scratch func() (string, error)
}

func NewIn(scratch func() (string, error)) model.BackendFactory {
	return func(ctx context.Context, p model.Profile, log *slog.Logger) (any, error) {
		b, err := New(ctx, p, log)
		if own, ok := b.(*Backend); ok {
			own.scratch = scratch
		}
		return b, err
	}
}

func (b *Backend) newScratch() (string, error) {
	if b.scratch == nil {
		return os.MkdirTemp("", "tenant-claude-")
	}
	return b.scratch()
}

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
	scratch, err := b.newScratch()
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
	resp, err := buildResponse(res, adapter, req.Tools)
	if err != nil {
		return nil, err
	}
	b.logCall(res, resp, time.Since(start))
	return resp, nil
}

func (b *Backend) logCall(res *cliResult, resp *model.GenerateResponse, took time.Duration) {
	fields := []any{
		"model", b.profile.Model, "session", res.SessionID,
		"turns", res.NumTurns, "dur", took.Round(time.Millisecond),
		"in", res.Usage.InputTokens, "out", res.Usage.OutputTokens,
		"cache_read", res.Usage.CacheReadInputTokens, "cost_usd", res.TotalCostUSD}
	if slices.ContainsFunc(resp.ToolCalls, noArguments) {
		fields = append(fields, "empty_call_shape", toolfmt.CallShapes(res.Result))
	}
	b.log.Debug("claudecode call complete", fields...)
}

func noArguments(tc model.ToolCall) bool {
	var args map[string]json.RawMessage
	return json.Unmarshal(tc.Arguments, &args) == nil && len(args) == 0
}

func dropScratch(dir string) {
	if err := os.RemoveAll(dir); err != nil {
		model.ScratchNotRemoved.Log(context.Background(), "path", dir, "err", err)
	}
}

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

func cliArgs(p model.Profile, scratch, system string, images bool, extra []string) ([]string, error) {
	args := []string{"-p", "--output-format", "stream-json", "--verbose",
		"--strict-mcp-config", "--setting-sources", "", "--disable-slash-commands", "--no-session-persistence"}
	tools := ""
	if images {
		tools = "Read"
	}
	args = append(args, "--tools", tools)
	if p.Model != "" {
		args = append(args, "--model", p.Model)
	}
	if p.ReasoningEffort != "" {
		args = append(args, "--effort", p.ReasoningEffort)
	}
	if system != "" {
		f := filepath.Join(scratch, "system.txt")
		if err := os.WriteFile(f, []byte(system), 0o600); err != nil {
			return nil, err
		}
		args = append(args, "--system-prompt-file", f)
	}
	return append(args, extra...), nil
}

var extraArgsLogged sync.Once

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

func (b *Backend) TokenCount(_ context.Context, text string) (int, error) {
	n := len(text) / 4
	if n == 0 && len(text) > 0 {
		return 1, nil
	}
	return n, nil
}

const resultRule = "A tool's result exists only once Tenant returns it. Never state what a file, record or page contains unless a tool result in this conversation shows it: when a task needs data you have not read, make the calls and stop, and answer after the results arrive."

func buildPrompt(req model.GenerateRequest, adapter toolfmt.Adapter) (system, prompt string, err error) {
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
			sys.WriteString("\n" + resultRule)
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
		default:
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

func buildResponse(res *cliResult, adapter toolfmt.Adapter, tools []model.ToolSpec) (*model.GenerateResponse, error) {
	out := &model.GenerateResponse{
		FinishReason: "stop",
		Usage: model.Usage{
			PromptTokens:     res.Usage.InputTokens + res.Usage.CacheReadInputTokens + res.Usage.CacheCreationInputTokens,
			CompletionTokens: res.Usage.OutputTokens,
			CachedTokens:     res.Usage.CacheReadInputTokens,
			CacheReported:    true,
		},
	}
	out.Usage.TotalTokens = out.Usage.PromptTokens + out.Usage.CompletionTokens
	out.Usage.Summed = res.NumTurns > 1

	raw := res.Result
	calls, err := adapter.ParseToolCalls(raw)
	switch {
	case err != nil:
		calls = nil
	case len(calls) == 0 && len(tools) > 0:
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

var (
	invokeOpenRE  = regexp.MustCompile(`<(?:\w+:)?invoke name=(?:"([^"]*)"|'([^']*)')>`)
	invokeCloseRE = regexp.MustCompile(`^\s*</(?:\w+:)?invoke>`)
	paramOpenRE   = regexp.MustCompile(`^\s*<(?:\w+:)?parameter name=(?:"([^"]*)"|'([^']*)')>`)
	paramCloseRE  = regexp.MustCompile(`</(?:\w+:)?parameter>`)
	paramNextRE   = regexp.MustCompile(`^\s*(?:<(?:\w+:)?parameter name=|</(?:\w+:)?invoke>)`)
	invokeWrapRE  = regexp.MustCompile(`</?(?:\w+:)?function_calls>`)
)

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
		case n == 0:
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

type invokeParam struct{ name, value string }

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

func tagName(s string, m []int) string {
	if m[2] >= 0 {
		return s[m[2]:m[3]]
	}
	return s[m[4]:m[5]]
}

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

type paramSchema struct {
	Type  any           `json:"type"`
	AnyOf []paramSchema `json:"anyOf"`
	OneOf []paramSchema `json:"oneOf"`
}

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

func stringParams(schema json.RawMessage) map[string]bool {
	var s struct {
		Properties map[string]paramSchema `json:"properties"`
	}
	_ = json.Unmarshal(schema, &s)
	out := make(map[string]bool, len(s.Properties))
	for name, p := range s.Properties {
		out[name] = p.allowsString()
	}
	return out
}

func pastCall(adapter toolfmt.Adapter, tc model.ToolCall) string {
	args := tc.Arguments
	if !json.Valid(args) {
		args = json.RawMessage(`{}`)
	}
	if adapter.Name() != "qwen" {
		return tc.Name + "(" + string(args) + ")"
	}
	name, _ := json.Marshal(tc.Name)
	return fmt.Sprintf("<tool_call>\n{\"name\": %s, \"arguments\": %s}\n</tool_call>", name, args)
}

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
			if json.Unmarshal(c.Content, &text) != nil {
				text = string(c.Content)
			}
			f(c.ToolUseID, "", "", true, text, c.IsError)
		}
	}
}

func classifyCLIFailure(stderr, stdout string) error {
	msg := strings.TrimSpace(stderr)
	if msg == "" {
		msg = strings.TrimSpace(stdout)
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

func (b *Backend) resolveBin() (string, error) {
	b.binOnce.Do(func() {
		b.bin, b.binErr = discoverBinary(b.profile.Endpoint)
		if b.binErr == nil {
			b.log.Info("claudecode backend using binary", "path", b.bin)
		}
	})
	return b.bin, b.binErr
}

func DiscoverBinary(endpoint string) (string, error) { return discoverBinary(endpoint) }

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
