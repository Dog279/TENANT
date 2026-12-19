package main

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"tenant/internal/control"
	"tenant/internal/procprotect"
)

const (
	e2eProcEnv = "TENANT_FLEET_E2E_PROC"
	e2eDistro  = "Ubuntu-24.04"
	e2eWait    = 90 * time.Second
)

type e2eSpec struct {
	Argv    []string          `json:"argv"`
	Env     map[string]string `json:"env,omitempty"`
	Answer  *string           `json:"answer,omitempty"`
	Hold    bool              `json:"hold,omitempty"`
	Model   bool              `json:"model,omitempty"`
	Shipped bool              `json:"shipped,omitempty"`
	Scratch string            `json:"scratch,omitempty"`
}

func TestFleetE2EProcess(t *testing.T) {
	enc := os.Getenv(e2eProcEnv)
	if enc == "" {
		t.Skip("the fleet's end-to-end tests start this")
	}
	_ = os.Unsetenv(e2eProcEnv)
	var spec e2eSpec
	raw, err := base64.RawURLEncoding.DecodeString(enc)
	if err == nil {
		err = json.Unmarshal(raw, &spec)
	}
	if err != nil || len(spec.Argv) == 0 {
		fmt.Fprintln(os.Stderr, "e2e helper: bad orders:", err)
		os.Exit(9)
	}
	time.AfterFunc(45*time.Minute, func() { os.Exit(4) })
	protection = procprotect.Protect()
	for k, v := range spec.Env {
		_ = os.Setenv(k, v)
	}
	e2eUpdateSeams(spec)
	e2eRehomeSeams()
	if spec.Hold {
		fmt.Printf("E2E-PID %d\n", os.Getpid())
		go e2eHold()
	}
	if spec.Answer != nil {
		fleetAsk = func(string) (string, error) { return *spec.Answer, nil }
	}
	fleetWatchInterval = 200 * time.Millisecond
	if spec.Shipped {
		fleetWatchInterval, childPoll = settingsWatchInterval, time.Second
	}
	runCmd = func(_ context.Context, name string, a ...string) (string, error) {
		if spec.Scratch == "" {
			return notLoaded(name, a)
		}
		f, err := os.OpenFile(filepath.Join(spec.Scratch, "service-manager.log"), os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
		if err != nil {
			return "", err
		}
		defer f.Close()
		if _, err = fmt.Fprintln(f, strings.Join(append([]string{name}, a...), " ")); err != nil {
			return "", err
		}
		return notLoaded(name, a)
	}
	signsBinaries = false
	if spec.Scratch != "" {
		_ = os.MkdirAll(spec.Scratch, 0o700)
		_ = os.Setenv("TENANT_CHILD_HELPER_UNITS", filepath.Join(spec.Scratch, "units"))
	}
	childHelperSeams()
	killChildrenOnExit()

	argv := spec.Argv
	if spec.Model {
		endpoint := scriptedModel()
		argv = append(argv, "--backend", "vllm", "--vllm-endpoint", endpoint, "--vllm-model", "scripted", "--vllm-tool-format", "openai",
			"--embed-endpoint", endpoint, "--allow-no-memory")
	}
	if argv[0] == "serve" {
		if i := slices.Index(argv, "--config"); i >= 0 && i+1 < len(argv) && !slices.Contains(argv, "--dashboard=false") {
			if tok, err := resolveDashboardAuth(argv[i+1], ""); err == nil {
				fmt.Println("E2E-TOKEN " + tok)
			}
		}
	}
	c := cliRegistry().Lookup(argv[0])
	if c == nil {
		fmt.Fprintln(os.Stderr, "e2e helper: unknown command", argv[0])
		os.Exit(9)
	}
	procprotect.Ordinary(func() { err = c.Run(context.Background(), argv[1:]) })
	sessionEndFinished()
	if err != nil && err.Error() != "" {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
	}
	os.Exit(exitCode(err))
}

func e2eHold() {
	sc := bufio.NewScanner(os.Stdin)
	for sc.Scan() {
		if sc.Text() == "stats" {
			cpu, rss := selfUsage()
			fmt.Printf("E2E-STATS %d %d %d\n", runtime.NumGoroutine(), cpu.Nanoseconds(), rss)
		}
		if cmd, ok := strings.CutPrefix(sc.Text(), "memory "); ok {
			fmt.Println("E2E-MEMORY " + e2eMemory(cmd))
		}
	}
	os.Exit(3)
}

const e2eScriptMark = "E2E-SCRIPT"

var (
	e2eCallLine = regexp.MustCompile(`(?m)^CALL (\S+) (\{.*\})\s*$`)
	e2eCallSeq  atomic.Int64
)

type e2eTold struct {
	Results []string `json:"results"`
	Tools   []string `json:"tools"`
	Fleet   string   `json:"fleet"`
}

func scriptedModel() string {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		fmt.Fprintln(os.Stderr, "e2e helper: scripted model:", err)
		os.Exit(9)
	}
	go func() { _ = http.Serve(ln, http.HandlerFunc(scriptedChat)) }()
	return "http://" + ln.Addr().String()
}

func scriptedChat(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/embeddings") && os.Getenv(e2eEmbedEnv) != "" {
		scriptedEmbed(w, r)
		return
	}
	if r.Method != http.MethodPost || !strings.HasSuffix(r.URL.Path, "/chat/completions") {
		http.NotFound(w, r)
		return
	}
	var req struct {
		Stream   bool `json:"stream"`
		Messages []struct {
			Role      string            `json:"role"`
			Content   json.RawMessage   `json:"content"`
			ToolCalls []json.RawMessage `json:"tool_calls"`
		} `json:"messages"`
		Tools []struct {
			Function struct {
				Name string `json:"name"`
			} `json:"function"`
		} `json:"tools"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 64<<20)).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	var script [][]string
	told := e2eTold{}
	finished := false
	var system string
	for _, m := range req.Messages {
		text := scriptedText(m.Content)
		switch {
		case m.Role == "system":
			system += text + "\n"
		case m.Role == "user" && strings.Contains(text, e2eScriptMark):
			script, told.Results, finished = e2eCallLine.FindAllStringSubmatch(text, -1), nil, false
		case m.Role == "tool":
			told.Results = append(told.Results, text)
		case m.Role == "assistant" && len(m.ToolCalls) == 0:
			finished = true
		}
	}
	switch {
	case len(req.Tools) == 0 || script == nil || finished:
		scriptedAnswer(w, req.Stream, "ok", nil)
	case len(told.Results) < len(script):
		scriptedAnswer(w, req.Stream, "", script[len(told.Results)])
	default:
		for _, tool := range req.Tools {
			told.Tools = append(told.Tools, tool.Function.Name)
		}
		if i := strings.Index(system, "Fleet:"); i >= 0 {
			told.Fleet = system[i:min(len(system), i+4096)]
		}
		raw, _ := json.Marshal(told)
		fmt.Println("E2E-TURN " + base64.RawURLEncoding.EncodeToString(raw))
		scriptedAnswer(w, req.Stream, "done", nil)
	}
}

const e2eEmbedEnv = "TENANT_FLEET_E2E_EMBED"

func scriptedEmbed(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Input []string `json:"input"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 64<<20)).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	type item struct {
		Embedding []float32 `json:"embedding"`
		Index     int       `json:"index"`
	}
	out := struct {
		Data []item `json:"data"`
	}{}
	for i, s := range req.Input {
		out.Data = append(out.Data, item{Embedding: []float32{float32(len(s) % 97), float32(strings.Count(s, " ") % 13), 1}, Index: i})
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(out)
}

func scriptedText(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var parts []struct {
		Text string `json:"text"`
	}
	_ = json.Unmarshal(raw, &parts)
	for _, p := range parts {
		s += p.Text
	}
	return s
}

func scriptedAnswer(w http.ResponseWriter, stream bool, text string, call []string) {
	var delta, message map[string]any
	finish := "stop"
	if call != nil {
		id := fmt.Sprintf("e2e%d", e2eCallSeq.Add(1))
		fn := map[string]any{"name": call[1], "arguments": call[2]}
		delta = map[string]any{"tool_calls": []any{map[string]any{"index": 0, "id": id, "function": fn}}}
		message = map[string]any{"role": "assistant", "content": "", "tool_calls": []any{map[string]any{"id": id, "type": "function", "function": fn}}}
		finish = "tool_calls"
	} else {
		delta = map[string]any{"content": text}
		message = map[string]any{"role": "assistant", "content": text}
	}
	if !stream {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": message, "finish_reason": finish}}})
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	frame, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"delta": delta, "finish_reason": finish}}})
	fmt.Fprintf(w, "data: %s\n\ndata: [DONE]\n\n", frame)
}

func e2eScript(calls ...string) string {
	return e2eScriptMark + "\n" + strings.Join(calls, "\n")
}

func e2eCall(tool string, args map[string]any) string {
	if args == nil {
		args = map[string]any{}
	}
	raw, _ := json.Marshal(args)
	return "CALL " + tool + " " + string(raw)
}

type e2eHost struct {
	t      *testing.T
	wsl    bool
	bin    string
	root   string
	os     string
	rehome []string
}

var e2eHomeVars = []string{"HOME", "USERPROFILE", "APPDATA", "LOCALAPPDATA", "XDG_CONFIG_HOME", "XDG_DATA_HOME"}

func thisHost(t *testing.T) *e2eHost {
	t.Helper()
	h := &e2eHost{t: t, bin: os.Args[0], root: realTemp(t), os: runtime.GOOS}
	t.Cleanup(func() { e2eRemoveAll(h.root) })
	if err := os.MkdirAll(h.join("home"), 0o700); err != nil {
		t.Fatal(err)
	}
	return h
}

func e2eRemoveAll(dir string) {
	if runtime.GOOS != "windows" {
		return
	}
	for deadline := time.Now().Add(30 * time.Second); os.RemoveAll(dir) != nil && time.Now().Before(deadline); {
		time.Sleep(200 * time.Millisecond)
	}
}

func (h *e2eHost) join(elem ...string) string {
	if h.wsl {
		return path.Join(append([]string{h.root}, elem...)...)
	}
	return filepath.Join(append([]string{h.root}, elem...)...)
}

func (h *e2eHost) command(spec e2eSpec) *exec.Cmd {
	raw, _ := json.Marshal(spec)
	orders := e2eProcEnv + "=" + base64.RawURLEncoding.EncodeToString(raw)
	home := h.join("home")
	var cmd *exec.Cmd
	if h.wsl {
		cmd = exec.Command("wsl.exe", "-d", e2eDistro, "-e", "env", "HOME="+home, "XDG_CONFIG_HOME="+home, "XDG_DATA_HOME="+home,
			"TMPDIR=/tmp", h.bin, "-test.run=^TestFleetE2EProcess$")
		cmd.Env = append(os.Environ(), orders, "WSLENV="+e2eProcEnv+"/u")
	} else {
		cmd = exec.Command(h.bin, "-test.run=^TestFleetE2EProcess$")
		cmd.Env = append(os.Environ(), orders, "GODEBUG=clobberfree=1")
		vars := e2eHomeVars
		if h.rehome != nil {
			vars = h.rehome
		}
		for _, env := range vars {
			cmd.Env = append(cmd.Env, env+"="+home)
		}
	}
	e2eQuiet(cmd)
	return cmd
}

func (h *e2eHost) run(spec e2eSpec) (stdout, stderr string, exit int) {
	h.t.Helper()
	cmd := h.command(spec)
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil && cmd.ProcessState == nil {
		h.t.Fatalf("tenant %v did not run: %v", spec.Argv, err)
	}
	return strings.ReplaceAll(out.String(), "\r\n", "\n"), strings.ReplaceAll(errb.String(), "\r\n", "\n"), cmd.ProcessState.ExitCode()
}

func (h *e2eHost) say(word string) string {
	if h.os == "windows" {
		return "Write-Output " + word
	}
	return "echo " + word
}

func (h *e2eHost) sayJoined(a, b string) string {
	if h.os == "windows" {
		return fmt.Sprintf("Write-Output ('%s'+'%s')", a, b)
	}
	return fmt.Sprintf(`printf '%%s%%s\n' '%s' '%s'`, a, b)
}

func (h *e2eHost) touch(file string) string {
	if h.os == "windows" {
		return fmt.Sprintf("Set-Content -LiteralPath '%s' -Value made", file)
	}
	return fmt.Sprintf("touch '%s'", file)
}

func (h *e2eHost) slow(start string, secs int, end, word string) string {
	if h.os == "windows" {
		return fmt.Sprintf("Set-Content -LiteralPath '%s' -Value started; Start-Sleep -Seconds %d; Set-Content -LiteralPath '%s' -Value ended; Write-Output %s", start, secs, end, word)
	}
	return fmt.Sprintf("echo started > '%s'; sleep %d; echo ended > '%s'; echo %s", start, secs, end, word)
}

type e2eLines struct {
	mu   sync.Mutex
	part []byte
	all  []string
}

func (l *e2eLines) Write(b []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.part = append(l.part, b...)
	for {
		i := bytes.IndexByte(l.part, '\n')
		if i < 0 {
			return len(b), nil
		}
		l.all = append(l.all, strings.TrimRight(string(l.part[:i]), "\r"))
		l.part = l.part[i+1:]
	}
}

func (l *e2eLines) count() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.all)
}

func (l *e2eLines) find(from int, substr string) (int, string, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for i := from; i < len(l.all); i++ {
		if strings.Contains(l.all[i], substr) {
			return i, l.all[i], true
		}
	}
	return 0, "", false
}

func (l *e2eLines) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	var keep []string
	for _, s := range l.all {
		if !strings.HasPrefix(s, "E2E-TURN ") && !strings.HasPrefix(s, "E2E-TOKEN ") {
			keep = append(keep, s)
		}
	}
	return strings.Join(keep, "\n")
}

type e2eProc struct {
	t        *testing.T
	host     *e2eHost
	what     string
	cmd      *exec.Cmd
	in       io.WriteCloser
	out, err *e2eLines
	done     chan struct{}
	pid      string
	stats    int
}

func (h *e2eHost) start(what string, spec e2eSpec) *e2eProc {
	h.t.Helper()
	spec.Hold = true
	p := &e2eProc{t: h.t, host: h, what: what, cmd: h.command(spec), out: &e2eLines{}, err: &e2eLines{}, done: make(chan struct{})}
	p.cmd.Stdout, p.cmd.Stderr = p.out, p.err
	var err error
	if p.in, err = p.cmd.StdinPipe(); err != nil {
		h.t.Fatal(err)
	}
	if err := p.cmd.Start(); err != nil {
		h.t.Fatal(err)
	}
	go func() {
		_ = p.cmd.Wait()
		close(p.done)
	}()
	h.t.Cleanup(p.stop)
	_, line := p.await(0, "E2E-PID ", "the process starts")
	p.pid = strings.TrimPrefix(line, "E2E-PID ")
	if !h.wsl {
		if err := e2eProtected(p.pid); err != nil {
			h.t.Errorf("%s is not a protected process (TEN-535): %v", what, err)
		}
	}
	return p
}

func (p *e2eProc) said() string {
	return fmt.Sprintf("%s printed:\n%s\n%s", p.what, p.out, p.err)
}

func (p *e2eProc) exited() bool {
	select {
	case <-p.done:
		return true
	default:
		return false
	}
}

func (p *e2eProc) await(from int, substr, what string) (int, string) {
	p.t.Helper()
	for deadline := time.Now().Add(e2eWait); ; time.Sleep(20 * time.Millisecond) {
		if i, line, ok := p.out.find(from, substr); ok {
			return i, line
		}
		if p.exited() {
			if i, line, ok := p.out.find(from, substr); ok {
				return i, line
			}
			p.t.Fatalf("%s ended before %s\n%s", p.what, what, p.said())
		}
		if time.Now().After(deadline) {
			p.t.Fatalf("after %s: %s\n%s", e2eWait, what, p.said())
		}
	}
}

func (p *e2eProc) ended(what string) {
	p.t.Helper()
	select {
	case <-p.done:
	case <-time.After(e2eWait):
		p.t.Fatalf("after %s: %s\n%s", e2eWait, what, p.said())
	}
}

func (p *e2eProc) stop() {
	_ = p.in.Close()
	select {
	case <-p.done:
	case <-time.After(30 * time.Second):
		p.kill()
		p.t.Errorf("%s had to be killed", p.what)
	}
}

func (p *e2eProc) kill() {
	if p.host.wsl && p.pid != "" {
		k := exec.Command("wsl.exe", "-d", e2eDistro, "-e", "kill", "-9", p.pid)
		e2eQuiet(k)
		_ = k.Run()
	}
	_ = p.cmd.Process.Kill()
	<-p.done
}

func (p *e2eProc) usage() (goroutines int, cpu time.Duration, rss int64) {
	p.t.Helper()
	if _, err := io.WriteString(p.in, "stats\n"); err != nil {
		p.t.Fatalf("%s: %v", p.what, err)
	}
	i, line := p.await(p.stats, "E2E-STATS ", "the process says what it has cost")
	p.stats = i + 1
	var ns int64
	if _, err := fmt.Sscanf(line, "E2E-STATS %d %d %d", &goroutines, &ns, &rss); err != nil {
		p.t.Fatalf("%s: %q: %v", p.what, line, err)
	}
	return goroutines, time.Duration(ns), rss
}

type e2eMaster struct {
	t         *testing.T
	host      *e2eHost
	cfg, data string
	flags     []string
	scripted  bool
	master    bool
	digits    bool
	shipped   bool
	env       map[string]string
	proc      *e2eProc
	dash      string
	dashAddr  string
	token     string
	fleet     string
	turns     int
	client    *http.Client
}

func (h *e2eHost) master(scripted bool, flags ...string) *e2eMaster {
	return &e2eMaster{t: h.t, host: h, cfg: h.join("master-cfg"), data: h.join("master-data"), flags: flags, scripted: scripted,
		client: &http.Client{Timeout: 30 * time.Second}}
}

func (m *e2eMaster) serve() {
	m.t.Helper()
	argv := append([]string{"serve", "--config", m.cfg, "--data", m.data, "--self-improve=false"}, m.flags...)
	if m.scripted {
		argv = append(argv, "--dashboard-addr", cmp.Or(m.dashAddr, "127.0.0.1:0"))
	} else {
		argv = append(argv, "--backend", "echo", "--dashboard=false")
	}
	m.proc = m.host.start("serve", e2eSpec{Argv: argv, Model: m.scripted, Shipped: m.shipped, Env: m.env})
	m.turns, m.fleet = 0, ""
	if m.scripted {
		_, line := m.proc.await(0, "E2E-TOKEN ", "serve has a dashboard token")
		m.token = strings.TrimPrefix(line, "E2E-TOKEN ")
		_, line = m.proc.await(0, "dashboard (control + chat + approvals): ", "serve says where its dashboard is")
		m.dash = strings.TrimSpace(line[strings.Index(line, "http://"):])
	}
	m.proc.await(0, "running 24/7", "serve is up")
	if m.master {
		m.listening(0)
	}
}

var e2eListening = regexp.MustCompile(`fleet: listening on (127\.0\.0\.1:\d+)`)

func (m *e2eMaster) listening(from int) {
	m.t.Helper()
	_, line := m.proc.await(from, "fleet: listening on ", "serve listens for its fleet")
	found := e2eListening.FindStringSubmatch(line)
	if found == nil {
		m.t.Fatalf("serve listens for its fleet somewhere that is not a loopback port: %q", line)
	}
	m.fleet = found[1]
}

func (m *e2eMaster) cli(answer *string, args ...string) (stdout, stderr string, exit int) {
	m.t.Helper()
	return m.host.run(e2eSpec{Argv: append(args, "--config", m.cfg, "--data", m.data), Answer: answer})
}

func (m *e2eMaster) must(answer *string, args ...string) string {
	m.t.Helper()
	out, errOut, exit := m.cli(answer, args...)
	if exit != 0 {
		m.t.Fatalf("tenant %s: exit %d\n%s\n%s", strings.Join(args, " "), exit, out, errOut)
	}
	return out + errOut
}

func (m *e2eMaster) init(dial string) {
	m.t.Helper()
	from := m.proc.out.count()
	m.must(nil, "fleet", "init", "--listen", "127.0.0.1:0", "--wait", "60s")
	m.master = true
	m.listening(from)
	if dial == "" {
		dial = m.fleet
	}
	m.must(nil, "fleet", "init", "--address", dial)
}

func (m *e2eMaster) schemes(from int) {
	m.t.Helper()
	m.proc.await(from, "fleet scheme change", "serve reads the scheme the command line saved")
}

func (m *e2eMaster) api(method, route string, body, out any) (int, string) {
	m.t.Helper()
	var rd io.Reader
	if body != nil {
		raw, _ := json.Marshal(body)
		rd = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, m.dash+route, rd)
	if err != nil {
		m.t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+m.token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := m.client.Do(req)
	if err != nil {
		m.t.Fatalf("%s %s: %v\n%s", method, route, err, m.proc.said())
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if out != nil && resp.StatusCode == http.StatusOK {
		if err := json.Unmarshal(raw, out); err != nil {
			m.t.Fatalf("%s %s: %v\n%s", method, route, err, raw)
		}
	}
	return resp.StatusCode, string(raw)
}

type e2eTurn struct {
	e2eTold
	Cards []control.PendingApproval
}

func (m *e2eMaster) begin(script string) {
	m.t.Helper()
	m.turns = m.proc.out.count()
	if code, body := m.api(http.MethodPost, "/chat/send", map[string]string{"text": script}, nil); code != http.StatusOK || strings.Contains(body, "Not sent") {
		m.t.Fatalf("the dashboard did not take the message: %d\n%s", code, body)
	}
}

func (m *e2eMaster) cards() []control.PendingApproval {
	m.t.Helper()
	var pending []control.PendingApproval
	if code, body := m.api(http.MethodGet, "/api/approvals", nil, &pending); code != http.StatusOK {
		m.t.Fatalf("the approval queue: %d %s", code, body)
	}
	return pending
}

func (m *e2eMaster) decide(card control.PendingApproval, decision string) {
	m.t.Helper()
	if code, body := m.api(http.MethodPost, "/api/approvals/"+card.ID, map[string]string{"decision": decision}, nil); code != http.StatusOK {
		m.t.Fatalf("answering %s with %s: %d %s", card.ID, decision, code, body)
	}
}

func (m *e2eMaster) approve(done func() bool) {
	seen := map[string]bool{}
	for !done() {
		var pending []control.PendingApproval
		req, err := http.NewRequest(http.MethodGet, m.dash+"/api/approvals", nil)
		if err != nil {
			return
		}
		req.Header.Set("Authorization", "Bearer "+m.token)
		if resp, err := m.client.Do(req); err == nil {
			_ = json.NewDecoder(resp.Body).Decode(&pending)
			_ = resp.Body.Close()
		}
		for _, card := range pending {
			if seen[card.ID] {
				continue
			}
			seen[card.ID] = true
			post, err := http.NewRequest(http.MethodPost, m.dash+"/api/approvals/"+card.ID, strings.NewReader(`{"decision":"approve"}`))
			if err != nil {
				return
			}
			post.Header.Set("Authorization", "Bearer "+m.token)
			post.Header.Set("Content-Type", "application/json")
			if resp, err := m.client.Do(post); err == nil {
				_ = resp.Body.Close()
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func (m *e2eMaster) finish(decide func(control.PendingApproval) string) e2eTurn {
	m.t.Helper()
	var turn e2eTurn
	seen := map[string]bool{}
	for deadline := time.Now().Add(3 * time.Minute); ; time.Sleep(50 * time.Millisecond) {
		for _, card := range m.cards() {
			if seen[card.ID] {
				continue
			}
			seen[card.ID] = true
			turn.Cards = append(turn.Cards, card)
			if decide != nil {
				if d := decide(card); d != "" {
					m.decide(card, d)
				}
			}
		}
		if _, line, ok := m.proc.out.find(m.turns, "E2E-TURN "); ok {
			raw, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(line, "E2E-TURN "))
			if err == nil {
				err = json.Unmarshal(raw, &turn.e2eTold)
			}
			if err != nil {
				m.t.Fatalf("the turn's report: %v", err)
			}
			break
		}
		if m.proc.exited() || time.Now().After(deadline) {
			m.t.Fatalf("the turn did not end\n%s", m.proc.said())
		}
	}
	m.idle()
	return turn
}

func (m *e2eMaster) idle() {
	m.t.Helper()
	for deadline := time.Now().Add(e2eWait); ; time.Sleep(50 * time.Millisecond) {
		var status struct {
			TurnActive bool `json:"turn_active"`
		}
		if code, _ := m.api(http.MethodGet, "/api/status", nil, &status); code == http.StatusOK && !status.TurnActive {
			return
		}
		if time.Now().After(deadline) {
			m.t.Fatalf("the agent is still in its turn\n%s", m.proc.said())
		}
	}
}

func (m *e2eMaster) stop() {
	m.t.Helper()
	if code, body := m.api(http.MethodPost, "/chat/stop", nil, nil); code >= 300 {
		m.t.Fatalf("the dashboard's stop: %d\n%s", code, body)
	}
	m.idle()
}

func (m *e2eMaster) turn(script string, decide func(control.PendingApproval) string) e2eTurn {
	m.t.Helper()
	m.begin(script)
	return m.finish(decide)
}

func (m *e2eMaster) one(tool string, args map[string]any, decision string) (string, []control.PendingApproval) {
	m.t.Helper()
	turn := m.turn(e2eScript(e2eCall(tool, args)), func(c control.PendingApproval) string {
		if c.Action == "sensitive_egress" {
			return "approve"
		}
		return decision
	})
	if len(turn.Results) != 1 {
		m.t.Fatalf("%s %v: the model was handed %d results: %q", tool, args, len(turn.Results), turn.Results)
	}
	var cards []control.PendingApproval
	for _, c := range turn.Cards {
		if c.Action != "sensitive_egress" {
			cards = append(cards, c)
		}
	}
	return turn.Results[0], cards
}

type e2eChild struct {
	t                     *testing.T
	host                  *e2eHost
	m                     *e2eMaster
	name, dir, id, digits string
	scratch               string
	shipped               bool
	env                   map[string]string
	proc                  *e2eProc
}

var e2eEnrolled = regexp.MustCompile(`Enrolled as (\S+) \((m[0-9a-f]{16})\)`)

func (m *e2eMaster) enroll(h *e2eHost, name string, flags ...string) *e2eChild {
	m.t.Helper()
	if !m.digits {
		m.must(nil, "fleet", "digits", "on")
		m.digits = true
	}
	c, out, errOut, exit, code := m.install(h, name, flags...)
	digits, enrolled := confirmationCode.FindStringSubmatch(out), e2eEnrolled.FindStringSubmatch(out)
	if exit != 0 || digits == nil || enrolled == nil || enrolled[1] != name {
		m.t.Fatalf("child install for %s: exit %d\n%s\n%s", name, exit, out, errOut)
	}
	if strings.Contains(out+errOut, code) {
		m.t.Errorf("child install printed the enrollment code")
	}
	c.digits, c.id = digits[1], enrolled[2]
	return c
}

func (m *e2eMaster) joinByCode(h *e2eHost, name string, flags ...string) *e2eChild {
	m.t.Helper()
	c, out, errOut, exit, code := m.install(h, name, flags...)
	enrolled := e2eEnrolled.FindStringSubmatch(out)
	if exit != 0 || enrolled == nil || enrolled[1] != name || !strings.Contains(out, "confirmed it with the enrollment code") || confirmationCode.MatchString(out) {
		m.t.Fatalf("child install for %s, on a master that asks for no digits: exit %d\n%s\n%s", name, exit, out, errOut)
	}
	if strings.Contains(out+errOut, code) {
		m.t.Errorf("child install printed the enrollment code")
	}
	c.id = enrolled[2]
	return c
}

func (m *e2eMaster) install(h *e2eHost, name string, flags ...string) (c *e2eChild, out, errOut string, exit int, code string) {
	m.t.Helper()
	c = &e2eChild{t: m.t, host: h, m: m, name: name, dir: h.join(name, "child"), scratch: h.join(name)}
	if !h.wsl {
		if err := os.MkdirAll(c.scratch, 0o700); err != nil {
			m.t.Fatal(err)
		}
	}
	code, errOut, exit = m.cli(nil, "fleet", "enroll", name)
	if code = strings.TrimSpace(code); exit != 0 || !strings.HasPrefix(code, "tntfleet2_") || strings.ContainsAny(code, " \n") {
		m.t.Fatalf("fleet enroll %s: exit %d, standard output %q\n%s", name, exit, code, errOut)
	}
	out, errOut, exit = h.run(e2eSpec{Argv: append([]string{"child", "install", "--dir", c.dir}, flags...),
		Env: map[string]string{childCodeEnv: code}, Scratch: c.scratch})
	return c, out, errOut, exit, code
}

func (c *e2eChild) confirm(set ...string) string {
	c.t.Helper()
	from := c.m.proc.out.count()
	args := []string{"fleet", "confirm", c.name}
	for _, s := range set {
		args = append(args, "--set", s)
	}
	out := c.m.must(&c.digits, args...)
	c.m.schemes(from)
	return out
}

func (c *e2eChild) run() {
	c.t.Helper()
	c.proc = c.host.start("child "+c.name, e2eSpec{Argv: []string{"child", "run", "--dir", c.dir}, Env: c.env, Scratch: c.scratch, Shipped: c.shipped})
}

func (c *e2eChild) tenant(verb string) (string, int) {
	c.t.Helper()
	out, errOut, exit := c.host.run(e2eSpec{Argv: []string{"child", verb, "--dir", c.dir}, Scratch: c.scratch})
	return out + errOut, exit
}

func (c *e2eChild) state(want string) string {
	c.t.Helper()
	var out string
	for deadline := time.Now().Add(e2eWait); ; time.Sleep(100 * time.Millisecond) {
		if out, _ = c.tenant("status"); strings.Contains(out, want) {
			return out
		}
		if time.Now().After(deadline) {
			said := ""
			if c.proc != nil {
				said = c.proc.said()
			}
			c.t.Fatalf("after %s `tenant child status` on %s does not say %q:\n%s\n%s", e2eWait, c.name, want, out, said)
		}
	}
}

func (m *e2eMaster) join(h *e2eHost, name string, flags ...string) *e2eChild {
	m.t.Helper()
	c := m.enroll(h, name, flags...)
	c.confirm()
	c.run()
	c.state("connected to the master")
	return c
}

type e2eWire struct {
	t    *testing.T
	addr string

	mu     sync.Mutex
	ln     net.Listener
	target string
	dead   bool
	record bool
	conns  []*e2eConn
	up     atomic.Int64
	down   atomic.Int64
}

type e2eConn struct {
	in, out  net.Conn
	up, down bytes.Buffer
}

func newE2EWire(t *testing.T) *e2eWire {
	t.Helper()
	w := &e2eWire{t: t}
	w.listen("127.0.0.1:0")
	t.Cleanup(w.close)
	return w
}

func (w *e2eWire) listen(addr string) {
	w.t.Helper()
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		w.t.Fatal(err)
	}
	w.mu.Lock()
	w.ln, w.addr = ln, ln.Addr().String()
	w.mu.Unlock()
	go func() {
		for {
			in, err := ln.Accept()
			if err != nil {
				return
			}
			w.mu.Lock()
			target := w.target
			w.mu.Unlock()
			out, err := net.DialTimeout("tcp", target, 5*time.Second)
			if err != nil {
				_ = in.Close()
				continue
			}
			c := &e2eConn{in: in, out: out}
			w.mu.Lock()
			w.conns = append(w.conns, c)
			w.mu.Unlock()
			go w.pump(out, in, &c.up, &w.up)
			go w.pump(in, out, &c.down, &w.down)
		}
	}()
}

func (w *e2eWire) pump(dst, src net.Conn, rec *bytes.Buffer, n *atomic.Int64) {
	b := make([]byte, 32<<10)
	for {
		k, err := src.Read(b)
		w.mu.Lock()
		dead := w.dead
		if k > 0 && w.record && rec.Len() < 16<<20 {
			rec.Write(b[:k])
		}
		w.mu.Unlock()
		if dead {
			if err != nil {
				return
			}
			continue
		}
		n.Add(int64(k))
		if k > 0 {
			if _, werr := dst.Write(b[:k]); werr != nil {
				err = werr
			}
		}
		if err != nil {
			_ = dst.Close()
			_ = src.Close()
			return
		}
	}
}

func (w *e2eWire) to(target string) {
	w.mu.Lock()
	w.target = target
	w.mu.Unlock()
}

func (w *e2eWire) kill() {
	w.mu.Lock()
	w.dead = true
	w.mu.Unlock()
}

func (w *e2eWire) mend() {
	w.mu.Lock()
	w.dead = false
	w.mu.Unlock()
	w.cut()
}

func (w *e2eWire) cut() {
	w.mu.Lock()
	conns := slices.Clone(w.conns)
	w.mu.Unlock()
	for _, c := range conns {
		_ = c.in.Close()
		_ = c.out.Close()
	}
}

func (w *e2eWire) away() {
	w.mu.Lock()
	ln := w.ln
	w.mu.Unlock()
	_ = ln.Close()
	w.cut()
}

func (w *e2eWire) back() {
	w.t.Helper()
	w.listen(w.addr)
}

func (w *e2eWire) close() {
	w.away()
}

func (w *e2eWire) recorded() (conns [][2][]byte) {
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, c := range w.conns {
		conns = append(conns, [2][]byte{bytes.Clone(c.up.Bytes()), bytes.Clone(c.down.Bytes())})
	}
	return conns
}
