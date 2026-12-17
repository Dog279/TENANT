package claudecode

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	"tenant/internal/logs/event"
	"tenant/internal/logs/event/eventtest"
	"tenant/internal/model"
)

// TestMain doubles as a fake claude CLI: with CLAUDECODE_FAKE set it answers
// one call, and chats on stderr as the real one can. Set to "echo", its answer
// is how it was started (fakeStart).
func TestMain(m *testing.M) {
	if os.Getenv("CLAUDECODE_FAKE") == "echo" {
		prompt, _ := io.ReadAll(os.Stdin)
		st := fakeStart{Args: os.Args[1:], Prompt: string(prompt)}
		st.Dir, _ = os.Getwd()
		entries, _ := os.ReadDir(st.Dir)
		st.Entries = len(entries)
		st.Files = map[string]string{}
		for _, e := range entries {
			b, _ := os.ReadFile(e.Name())
			st.Files[e.Name()] = string(b)
		}
		if i := slices.Index(st.Args, "--system-prompt-file"); i >= 0 && i+1 < len(st.Args) {
			b, _ := os.ReadFile(st.Args[i+1])
			st.System = string(b)
		}
		text, _ := json.Marshal(st)
		out, _ := json.Marshal(map[string]any{"type": "result", "subtype": "success", "result": string(text), "usage": map[string]int{}})
		fmt.Print(string(out))
		os.Exit(0)
	}
	if os.Getenv("CLAUDECODE_FAKE") != "" {
		_, _ = io.Copy(io.Discard, os.Stdin)
		fmt.Fprintln(os.Stderr, "a newer version is available")
		fmt.Print(`{"type":"result","subtype":"success","is_error":false,"result":"ok","session_id":"s","num_turns":1,"usage":{}}`)
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// A successful call's stderr and exit are filed in the model log, not thrown
// away (TEN-364).
func TestGenerateFilesStderrAndExit(t *testing.T) {
	t.Setenv("CLAUDECODE_FAKE", "1")
	em := eventtest.Capture(t)
	b := &Backend{
		profile: model.Profile{Endpoint: os.Args[0]},
		log:     slog.New(slog.NewTextHandler(io.Discard, nil)),
		ledger:  &ledger{path: filepath.Join(t.TempDir(), "usage.json")},
	}
	resp, err := b.Generate(context.Background(), model.GenerateRequest{Messages: []model.Message{{Role: "user", Content: "hi"}}})
	if err != nil || resp.Text != "ok" {
		t.Fatalf("Generate = %+v, %v", resp, err)
	}
	// Not the child's component events (internal/lifecycle).
	got := slices.DeleteFunc(em.Events(), func(e *event.Event) bool { return e.Log == "system" })
	var msgs []string
	for _, e := range got {
		if e.Log != "model" || fieldOf(e, "child") != "claude" {
			t.Errorf("filed %s %q %v", e.Log, e.Msg, e.Data)
		}
		msgs = append(msgs, e.Msg)
	}
	if len(msgs) != 3 || msgs[0] != "process started" || msgs[1] != "a newer version is available" || msgs[2] != "process exited" {
		t.Fatalf("filed %q", msgs)
	}
	if exit := got[2]; fieldOf(exit, "exit") != "0" || fieldOf(exit, "duration") == "" {
		t.Errorf("exit line = %v", exit.Data)
	}
}

func fieldOf(e *event.Event, key string) string {
	for _, f := range e.Data {
		if f.Key == key {
			return f.Text()
		}
	}
	return ""
}

// fakeStart is what the fake CLI reports of its own start.
type fakeStart struct {
	Args    []string          // its arguments
	Dir     string            // the folder it ran in
	Entries int               // how many entries that folder had
	System  string            // what the --system-prompt-file held
	Prompt  string            // what it read on stdin
	Files   map[string]string // what that folder held, by name
}

// startOf runs one call against the fake CLI and returns how it was started.
func startOf(t *testing.T, req model.GenerateRequest) fakeStart {
	t.Helper()
	t.Setenv("CLAUDECODE_FAKE", "echo")
	b := &Backend{
		profile: model.Profile{Endpoint: os.Args[0], Model: "opus", ToolFormat: "qwen"},
		log:     slog.New(slog.NewTextHandler(io.Discard, nil)),
		ledger:  &ledger{path: filepath.Join(t.TempDir(), "usage.json")},
	}
	resp, err := b.Generate(context.Background(), req)
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}
	var st fakeStart
	if err := json.Unmarshal([]byte(resp.Text), &st); err != nil {
		t.Fatalf("the fake's answer %q: %v", resp.Text, err)
	}
	return st
}

// follows reports whether args holds flag directly followed by value.
func follows(args []string, flag, value string) bool {
	i := slices.Index(args, flag)
	return i >= 0 && i+1 < len(args) && args[i+1] == value
}

// The CLI is only the way to the model (TEN-692): it starts with no tools of
// its own, none of the operator's connectors, settings or skills, no saved
// session, in an empty folder of the call's own that is gone afterwards, with
// Tenant's system prompt in place of its own.
func TestGenerateStartsTheCLIBare(t *testing.T) {
	t.Setenv(extraArgsEnv, "")
	st := startOf(t, model.GenerateRequest{
		Messages: []model.Message{{Role: "system", Content: "You are Tenant."}, {Role: "user", Content: "hi"}},
		Tools:    []model.ToolSpec{{Name: "list_tasks", Description: "List tasks", Parameters: json.RawMessage(`{"type":"object"}`)}},
	})
	if !follows(st.Args, "--tools", "") || !follows(st.Args, "--setting-sources", "") {
		t.Errorf("the CLI keeps tools or settings of its own: %q", st.Args)
	}
	for _, flag := range []string{"--strict-mcp-config", "--disable-slash-commands", "--no-session-persistence"} {
		if !slices.Contains(st.Args, flag) {
			t.Errorf("no %s in %q", flag, st.Args)
		}
	}
	for _, flag := range []string{"--append-system-prompt", "--add-dir", "--dangerously-skip-permissions"} {
		if slices.Contains(st.Args, flag) {
			t.Errorf("%s in %q", flag, st.Args)
		}
	}
	if !strings.Contains(st.System, "You are Tenant.") || !strings.Contains(st.System, "list_tasks") {
		t.Errorf("the system prompt file held %q", st.System)
	}
	here, _ := os.Getwd()
	if st.Dir == here || st.Entries != 0 {
		t.Errorf("the CLI ran in %s with %d entries, want an empty folder of its own (the test runs in %s)", st.Dir, st.Entries, here)
	}
	if _, err := os.Stat(st.Dir); !os.IsNotExist(err) {
		t.Errorf("the call's folder %s outlived the call: %v", st.Dir, err)
	}
}

// A request with images is the one that gets a CLI tool: Read, with no folder
// but its working one, which holds this call's copies of the images and
// nothing else of the attachments folder (TEN-493).
func TestGenerateGivesReadForImagesOnly(t *testing.T) {
	t.Setenv(extraArgsEnv, "")
	att := filepath.Join(t.TempDir(), "attachments")
	if err := os.Mkdir(att, 0o700); err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string]string{"a.png": "png-a", "b.jpg": "jpg-b", "other.png": "someone else's"} {
		if err := os.WriteFile(filepath.Join(att, name), []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// A relative path resolves from Tenant's working folder, not the CLI's.
	t.Chdir(att)
	st := startOf(t, model.GenerateRequest{Messages: []model.Message{
		{Role: "user", Content: "what is this?", Images: []model.Image{{Path: filepath.Join(att, "a.png")}}},
		{Role: "user", Content: "and this?", Images: []model.Image{{Path: "b.jpg"}, {Path: filepath.Join(att, "gone.png")}}},
	}})
	if !follows(st.Args, "--tools", "Read") || slices.Contains(st.Args, "--add-dir") {
		t.Errorf("want Read and no --add-dir: %q", st.Args)
	}
	if want := map[string]string{"image-1.png": "png-a", "image-2.jpg": "jpg-b"}; !reflect.DeepEqual(st.Files, want) {
		t.Errorf("the working folder held %q, want %q", st.Files, want)
	}
	for _, name := range []string{"saved at image-1.png", "saved at image-2.jpg", model.ReasonFileGone} {
		if !strings.Contains(st.Prompt, name) {
			t.Errorf("the prompt does not say %q:\n%s", name, st.Prompt)
		}
	}
	if strings.Contains(strings.ReplaceAll(st.Prompt, filepath.Join(att, "gone.png"), ""), att) {
		t.Errorf("the prompt names the attachments folder:\n%s", st.Prompt)
	}
}

// With every image gone the call gets no tool at all.
func TestGenerateNoReadWhenNoImageCopies(t *testing.T) {
	t.Setenv(extraArgsEnv, "")
	st := startOf(t, model.GenerateRequest{Messages: []model.Message{
		{Role: "user", Content: "hi", Images: []model.Image{{Path: filepath.Join(t.TempDir(), "gone.png")}}},
	}})
	if !follows(st.Args, "--tools", "") || st.Entries != 0 {
		t.Errorf("args %q, %d entries", st.Args, st.Entries)
	}
}

// What the operator adds with TENANT_CLAUDECODE_ARGS comes last.
func TestGenerateAppendsTheOperatorsFlags(t *testing.T) {
	t.Setenv(extraArgsEnv, "--fallback-model sonnet")
	st := startOf(t, model.GenerateRequest{Messages: []model.Message{{Role: "user", Content: "hi"}}})
	if n := len(st.Args); n < 2 || st.Args[n-2] != "--fallback-model" || st.Args[n-1] != "sonnet" {
		t.Errorf("args = %q", st.Args)
	}
}

// Extra arguments are said once, by their flags and never their values.
func TestExtraArgsLogsFlagsOnly(t *testing.T) {
	t.Setenv(extraArgsEnv, "--tools default --settings=/home/x/secret.json --model s3cr3t-model")
	extraArgsLogged = sync.Once{}
	t.Cleanup(func() { extraArgsLogged = sync.Once{} })
	var buf strings.Builder
	log := slog.New(slog.NewTextHandler(&buf, nil))
	if got := extraArgs(log); len(got) != 5 {
		t.Fatalf("extraArgs = %q", got)
	}
	extraArgs(log)
	out := buf.String()
	if strings.Count(out, "level=INFO") != 1 || strings.Count(out, "\n") != 1 {
		t.Fatalf("want one info line, got:\n%s", out)
	}
	for _, flag := range []string{"--tools", "--settings", "--model"} {
		if !strings.Contains(out, flag) {
			t.Errorf("%s not named: %s", flag, out)
		}
	}
	for _, value := range []string{"default", "secret", "s3cr3t"} {
		if strings.Contains(out, value) {
			t.Errorf("value %q logged: %s", value, out)
		}
	}
}
