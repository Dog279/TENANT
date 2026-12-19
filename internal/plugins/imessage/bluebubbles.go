package imessage

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

type httpDoer interface {
	Do(*http.Request) (*http.Response, error)
}

type Config struct {
	URL        string
	Password   string
	PrivateAPI bool
	HTTP       httpDoer
}

type Service struct {
	a          *api
	sendMethod string
}

func Open(cfg Config) (*Service, error) {
	if strings.TrimSpace(cfg.URL) == "" {
		return nil, fmt.Errorf("imessage: BlueBubbles server URL required (--bb-url or $BLUEBUBBLES_URL)")
	}
	u, err := url.Parse(cfg.URL)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return nil, fmt.Errorf("imessage: invalid BlueBubbles URL %q", cfg.URL)
	}
	if strings.TrimSpace(cfg.Password) == "" {
		return nil, fmt.Errorf("imessage: BlueBubbles password required (--bb-password or $BLUEBUBBLES_PASSWORD)")
	}
	h := cfg.HTTP
	if h == nil {
		h = http.DefaultClient
	}
	method := "apple-script"
	if cfg.PrivateAPI {
		method = "private-api"
	}
	return &Service{
		a:          &api{http: h, base: strings.TrimRight(u.String(), "/"), password: cfg.Password},
		sendMethod: method,
	}, nil
}

type api struct {
	http     httpDoer
	base     string
	password string
}

type apiError struct {
	Status int
	Msg    string
}

func (e *apiError) Error() string {
	return fmt.Sprintf("BlueBubbles error (HTTP %d): %s", e.Status, e.Msg)
}

func (a *api) do(ctx context.Context, method, path string, query url.Values, body, out any) error {
	if query == nil {
		query = url.Values{}
	}
	query.Set("password", a.password)
	full := a.base + "/api/v1" + path + "?" + query.Encode()

	var rdr io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rdr = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, full, rdr)
	if err != nil {
		return err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := a.http.Do(req)
	if err != nil {
		return fmt.Errorf("imessage: request: %w", err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)

	var env struct {
		Status  int             `json:"status"`
		Message string          `json:"message"`
		Error   json.RawMessage `json:"error"`
		Data    json.RawMessage `json:"data"`
	}
	_ = json.Unmarshal(data, &env)
	if resp.StatusCode/100 != 2 {
		msg := env.Message
		if msg == "" {
			msg = clip(string(data), 300)
		}
		return &apiError{Status: resp.StatusCode, Msg: msg}
	}
	if out != nil && len(env.Data) > 0 {
		return json.Unmarshal(env.Data, out)
	}
	return nil
}

func (s *Service) Ping(ctx context.Context) error {
	return s.a.do(ctx, "GET", "/ping", nil, nil, nil)
}

func tempGUID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return "tenant-" + hex.EncodeToString(b)
}

func clip(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}

func msToTime(ms int64) string {
	if ms <= 0 {
		return ""
	}
	return time.UnixMilli(ms).Format("2006-01-02 15:04")
}
