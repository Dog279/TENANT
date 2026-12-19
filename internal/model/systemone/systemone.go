package systemone

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

const (
	Noul   = "noul"
	Choice = "choice"
	Score  = "score"
)

type Question struct {
	Type         string `json:"type"`
	Instructions string `json:"instructions,omitempty"`
	Criteria     any    `json:"criteria,omitempty"`
}

type Answer struct {
	Type          string             `json:"type"`
	Noul          float64            `json:"noul"`
	Choice        string             `json:"choice"`
	Score         float64            `json:"score"`
	Confidence    float64            `json:"confidence"`
	Probabilities map[string]float64 `json:"probabilities"`
}

type Usage struct {
	InputTokens  int `json:"input_tokens"`
	OutputTokens int `json:"output_tokens"`
}

type Client struct {
	Endpoint string
	Model    string
	Key      string
	HTTP     *http.Client
}

const maxResponse = 1 << 20

var defaultHTTP = &http.Client{Timeout: 30 * time.Second}

func (c *Client) Decide(ctx context.Context, state any, qs map[string]Question) (map[string]Answer, Usage, error) {
	body, err := json.Marshal(struct {
		Model     string              `json:"model"`
		State     any                 `json:"state"`
		Questions map[string]Question `json:"questions"`
	}{c.Model, state, qs})
	if err != nil {
		return nil, Usage{}, err
	}
	url := strings.TrimRight(c.Endpoint, "/") + "/v1/systemone"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return nil, Usage{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	if c.Key != "" {
		req.Header.Set("Authorization", "Bearer "+c.Key)
	}
	hc := c.HTTP
	if hc == nil {
		hc = defaultHTTP
	}
	resp, err := hc.Do(req)
	if err != nil {
		return nil, Usage{}, fmt.Errorf("systemone: %w", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxResponse))
	if err != nil {
		return nil, Usage{}, fmt.Errorf("systemone: %w", err)
	}
	var out struct {
		Answers map[string]Answer `json:"answers"`
		Usage   Usage             `json:"usage"`
		Error   string            `json:"error"`
	}
	decodeErr := json.Unmarshal(raw, &out)
	if resp.StatusCode/100 == 2 && decodeErr != nil {
		return nil, Usage{}, fmt.Errorf("systemone: the answer isn't System One JSON (%v): %.120s", decodeErr, raw)
	}
	if resp.StatusCode/100 != 2 {
		msg := out.Error
		if msg == "" {
			msg = strings.TrimSpace(string(raw[:min(len(raw), 200)]))
		}
		return nil, Usage{}, fmt.Errorf("systemone: HTTP %d: %s", resp.StatusCode, msg)
	}
	for id := range qs {
		if _, ok := out.Answers[id]; !ok {
			return nil, out.Usage, errors.New("systemone: no answer for " + id)
		}
	}
	return out.Answers, out.Usage, nil
}
