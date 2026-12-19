package dashboard

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"tenant/internal/agent"
)

type wireSetCall struct {
	target string
	on     bool
}

type wireFakeTools struct {
	tools    []ToolInfo
	plugins  []string
	setRet   int
	setScope string
	setCalls []wireSetCall
}

func (f *wireFakeTools) ToolList() []ToolInfo { return f.tools }
func (f *wireFakeTools) Plugins() []string    { return f.plugins }

func (f *wireFakeTools) SetEnabled(target string, on bool) (int, string, error) {
	f.setCalls = append(f.setCalls, wireSetCall{target, on})
	return f.setRet, f.setScope, nil
}

func (f *wireFakeTools) SetPluginEnabled(label string, on bool) (int, string, error) {
	return 0, "plugin", nil
}

type wireFakeRunner struct{}

func (wireFakeRunner) Turn(context.Context, agent.TurnRequest) (*agent.TurnResult, error) {
	return &agent.TurnResult{}, nil
}
func (wireFakeRunner) Interject(string) {}

func wireServer(f *wireFakeTools) http.Handler {
	s := New(Config{Addr: "127.0.0.1", Auth: "secret"}, wireFakeRunner{}, f, nil, agent.NewBroker(0), nil)
	return s.secure(s.Handler())
}

func wireGet(t *testing.T, base, path, token string) (int, []byte) {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, base+path, nil)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET %s: %v", path, err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, b
}

func TestWireContract(t *testing.T) {
	f := &wireFakeTools{
		tools: []ToolInfo{
			{Name: "gmail.send", Plugin: "gmail", Enabled: true},
			{Name: "web.search", Plugin: "web", Enabled: true},
		},
		plugins: []string{"gmail", "web"},
		setRet:  1, setScope: "tool",
	}
	ts := httptest.NewServer(wireServer(f))
	defer ts.Close()

	t.Run("api/tools without token → 401", func(t *testing.T) {
		code, _ := wireGet(t, ts.URL, "/api/tools", "")
		if code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401", code)
		}
	})

	t.Run("api/tools with token → 200 + tool list", func(t *testing.T) {
		code, body := wireGet(t, ts.URL, "/api/tools", "secret")
		if code != http.StatusOK {
			t.Fatalf("status = %d, want 200 (body %q)", code, body)
		}
		var got []restToolView
		if err := json.Unmarshal(body, &got); err != nil {
			t.Fatalf("decode tool list: %v (body %q)", err, body)
		}
		if len(got) != 2 {
			t.Fatalf("tool list len = %d, want 2: %+v", len(got), got)
		}
		names := map[string]bool{got[0].Name: true, got[1].Name: true}
		if !names["gmail.send"] || !names["web.search"] {
			t.Fatalf("tool list = %+v, want gmail.send + web.search", got)
		}
	})

	t.Run("healthz without token → 200 (exempt)", func(t *testing.T) {
		code, body := wireGet(t, ts.URL, "/healthz", "")
		if code != http.StatusOK {
			t.Fatalf("status = %d, want 200 (healthz must be exempt)", code)
		}
		var m map[string]string
		if err := json.Unmarshal(body, &m); err != nil {
			t.Fatalf("decode healthz: %v (body %q)", err, body)
		}
		if m["status"] != "ok" {
			t.Fatalf("healthz body = %v, want status=ok", m)
		}
		if len(m) != 1 {
			t.Fatalf("healthz must expose no additional data: %v", m)
		}
	})

	t.Run("post api/tools/{name} with token toggles the fake", func(t *testing.T) {
		req, err := http.NewRequest(http.MethodPost, ts.URL+"/api/tools/gmail.send",
			strings.NewReader(`{"enabled":false}`))
		if err != nil {
			t.Fatalf("new request: %v", err)
		}
		req.Header.Set("Authorization", "Bearer secret")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("POST: %v", err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			b, _ := io.ReadAll(resp.Body)
			t.Fatalf("status = %d, want 200 (body %q)", resp.StatusCode, b)
		}
		if len(f.setCalls) != 1 {
			t.Fatalf("SetEnabled called %d times, want 1", len(f.setCalls))
		}
		if c := f.setCalls[0]; c.target != "gmail.send" || c.on != false {
			t.Fatalf("SetEnabled called with %+v, want {gmail.send false}", c)
		}
	})
}
