package route

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	DefaultModel = "hf.co/SupraLabs/Supra-Router-51M-gguf:Q4_K_M"

	DefaultTimeout   = 250 * time.Millisecond
	defaultKeepAlive = "-1s"
	maxResponseBytes = 1 << 20
)

type Signal struct {
	Domain          string
	Complexity      int
	Math            bool
	Code            bool
	Label           string
	Justification   string
	Raw             string
	Latency         time.Duration
	Endpoint, Model string
}

type Classifier interface {
	Classify(ctx context.Context, query string) (Signal, error)
}

type Supra struct {
	endpoint  string
	model     string
	timeout   time.Duration
	keepAlive string
	client    *http.Client
}

func (s *Supra) Warm(ctx context.Context) error {
	if s == nil || s.endpoint == "" {
		return errors.New("route: supra: endpoint required")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	body, err := json.Marshal(generateRequest{
		Model: s.model, Prompt: supraPrompt("ping"), Raw: true,
		Stream: false, KeepAlive: s.keepAlive,
	})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		s.endpoint+"/api/generate", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	resp, err := s.client.Do(req)
	if err != nil {
		return fmt.Errorf("route: supra: warm: %w", err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxResponseBytes+1))
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return fmt.Errorf("route: supra: warm returned HTTP %d", resp.StatusCode)
	}
	return nil
}

func NewSupra(endpoint, model string, timeout time.Duration) *Supra {
	if model == "" {
		model = DefaultModel
	}
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	return &Supra{
		endpoint:  strings.TrimRight(endpoint, "/"),
		model:     model,
		timeout:   timeout,
		keepAlive: defaultKeepAlive,
		client:    &http.Client{},
	}
}

type generateRequest struct {
	Model     string `json:"model"`
	Prompt    string `json:"prompt"`
	Raw       bool   `json:"raw"`
	Stream    bool   `json:"stream"`
	KeepAlive string `json:"keep_alive"`
}

type generateResponse struct {
	Response string `json:"response"`
	Error    string `json:"error"`
}

func (s *Supra) Classify(ctx context.Context, query string) (Signal, error) {
	start := time.Now()
	done := func(sig Signal) Signal {
		sig.Latency = time.Since(start)
		if s != nil {
			sig.Endpoint, sig.Model = hostOf(s.endpoint), s.model
		}
		return sig
	}
	fail := func(sig Signal, err error) (Signal, error) { return done(sig), err }
	if s == nil {
		return fail(Signal{}, errors.New("route: supra: nil classifier"))
	}
	if s.endpoint == "" {
		return fail(Signal{}, errors.New("route: supra: endpoint required"))
	}
	if ctx == nil {
		ctx = context.Background()
	}

	body, err := json.Marshal(generateRequest{
		Model: s.model, Prompt: supraPrompt(query), Raw: true,
		Stream: false, KeepAlive: s.keepAlive,
	})
	if err != nil {
		return fail(Signal{}, fmt.Errorf("route: supra: marshal request: %w", err))
	}
	callCtx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(callCtx, http.MethodPost,
		s.endpoint+"/api/generate", bytes.NewReader(body))
	if err != nil {
		return fail(Signal{}, fmt.Errorf("route: supra: build request: %w", err))
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")

	resp, err := s.client.Do(req)
	if err != nil {
		return fail(Signal{}, fmt.Errorf("route: supra: generate: %w", err))
	}
	defer resp.Body.Close()
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return fail(Signal{}, fmt.Errorf("route: supra: generate returned HTTP %d", resp.StatusCode))
	}
	rawJSON, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes+1))
	if err != nil {
		return fail(Signal{}, fmt.Errorf("route: supra: read response: %w", err))
	}
	if len(rawJSON) > maxResponseBytes {
		return fail(Signal{}, errors.New("route: supra: response exceeds 1 MiB"))
	}
	var out generateResponse
	if err := json.Unmarshal(rawJSON, &out); err != nil {
		return fail(Signal{}, fmt.Errorf("route: supra: decode response: %w", err))
	}
	if out.Error != "" {
		return fail(Signal{}, errors.New("route: supra: backend reported an error"))
	}
	sig, err := ParseSignal(out.Response)
	if err != nil {
		return fail(sig, err)
	}
	return done(sig), nil
}

func hostOf(endpoint string) string {
	u, err := url.Parse(endpoint)
	if err != nil {
		return ""
	}
	return u.Host
}

func ParseSignal(raw string) (Signal, error) {
	sig := Signal{Raw: raw}
	text := strings.TrimSpace(raw)
	if text == "" {
		return sig, errors.New("route: parse: empty output")
	}
	if strings.ContainsAny(text, "\r\n") {
		return sig, errors.New("route: parse: output must be one line")
	}
	parts := strings.Split(text, " | ")
	if len(parts) != 6 {
		return sig, fmt.Errorf("route: parse: expected 6 pipe-delimited fields, got %d", len(parts))
	}

	domain, err := field(parts[0], "Domain: ")
	if err != nil {
		return sig, err
	}
	complexity, err := field(parts[1], "Complexity: ")
	if err != nil {
		return sig, err
	}
	mathValue, err := field(parts[2], "Math: ")
	if err != nil {
		return sig, err
	}
	codeValue, err := field(parts[3], "Code: ")
	if err != nil {
		return sig, err
	}
	routeValue, err := field(parts[4], "Route: ")
	if err != nil {
		return sig, err
	}
	justification, err := field(parts[5], "Justification: ")
	if err != nil {
		return sig, err
	}

	n, err := strconv.Atoi(complexity)
	if err != nil || n < 1 || n > 5 || complexity != strconv.Itoa(n) {
		return sig, fmt.Errorf("route: parse: complexity %q outside integer range 1-5", complexity)
	}
	mathFlag, err := parseFlag("Math", mathValue)
	if err != nil {
		return sig, err
	}
	codeFlag, err := parseFlag("Code", codeValue)
	if err != nil {
		return sig, err
	}
	var label string
	switch routeValue {
	case "small model":
		label = "small"
	case "big model":
		label = "big"
	default:
		return sig, fmt.Errorf("route: parse: invalid route %q", routeValue)
	}

	sig.Domain = domain
	sig.Complexity = n
	sig.Math = mathFlag
	sig.Code = codeFlag
	sig.Label = label
	sig.Justification = justification
	return sig, nil
}

func field(part, prefix string) (string, error) {
	if !strings.HasPrefix(part, prefix) {
		return "", fmt.Errorf("route: parse: expected field %q", strings.TrimSuffix(prefix, ": "))
	}
	value := strings.TrimPrefix(part, prefix)
	if value == "" || value != strings.TrimSpace(value) {
		return "", fmt.Errorf("route: parse: field %q is empty or padded", strings.TrimSuffix(prefix, ": "))
	}
	return value, nil
}

func parseFlag(name, value string) (bool, error) {
	switch value {
	case "True", "yes":
		return true, nil
	case "False", "no":
		return false, nil
	default:
		return false, fmt.Errorf("route: parse: %s flag %q is not True/False or yes/no", name, value)
	}
}

func supraPrompt(query string) string {
	return "Task: " + query + "\nAnalysis: "
}
