package vllm

import (
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"tenant/internal/model"
)

func mockResponse(status int, body string) *http.Response {
	return &http.Response{
		StatusCode: status,
		Body:       io.NopCloser(strings.NewReader(body)),
		Header:     http.Header{},
	}
}

func TestClassifyHTTPError_BillingShaped429_BecomesInsufficientBalance(t *testing.T) {
	body := `{"error":{"code":"1113","message":"Insufficient balance or no resource package. Please recharge."}}`
	err := classifyHTTPError(mockResponse(429, body))
	if err == nil {
		t.Fatal("expected error")
	}
	if !errors.Is(err, model.ErrInsufficientBalance) {
		t.Errorf("billing-shaped 429 should map to ErrInsufficientBalance; got: %v", err)
	}
	if errors.Is(err, model.ErrRateLimited) {
		t.Errorf("billing-shaped 429 should NOT also be classified as ErrRateLimited; got: %v", err)
	}
	if !strings.Contains(err.Error(), "Insufficient balance") {
		t.Errorf("error text should preserve upstream message; got: %v", err)
	}
}

func TestClassifyHTTPError_GenuineRateLimit_StaysRateLimited(t *testing.T) {
	cases := []struct {
		name, body string
	}{
		{"openai shape", `{"error":{"type":"rate_limit_exceeded","message":"Too many requests"}}`},
		{"plain text", `Too Many Requests`},
		{"empty body", ``},
		{"vague tps", `{"error":"requests per minute exceeded"}`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := classifyHTTPError(mockResponse(429, c.body))
			if !errors.Is(err, model.ErrRateLimited) {
				t.Errorf("genuine 429 should map to ErrRateLimited; got: %v", err)
			}
			if errors.Is(err, model.ErrInsufficientBalance) {
				t.Errorf("genuine rate limit must NOT classify as insufficient balance; got: %v", err)
			}
		})
	}
}

func TestClassifyHTTPError_BillingPatternCoverage(t *testing.T) {
	cases := []struct {
		name, body string
	}{
		{"z.ai insufficient balance", `{"error":{"code":"1113","message":"Insufficient balance"}}`},
		{"underscored variant", `{"error":{"code":"insufficient_balance"}}`},
		{"z.ai no resource package", `{"error":{"message":"no resource package available"}}`},
		{"please recharge", `please recharge your account`},
		{"openai quota exhausted", `{"error":{"code":"quota_exhausted"}}`},
		{"openai quota exceeded", `quota exceeded for this month`},
		{"billing keyword", `{"error":{"type":"billing_error"}}`},
		{"out of credits", `you are out of credits`},
		{"openai insufficient_quota", `{"error":{"code":"insufficient_quota"}}`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := classifyHTTPError(mockResponse(429, c.body))
			if !errors.Is(err, model.ErrInsufficientBalance) {
				t.Errorf("body %q should match a billing pattern; got: %v", c.body, err)
			}
		})
	}
}

func TestClassifyHTTPError_OtherStatusesUnaffected(t *testing.T) {
	err := classifyHTTPError(mockResponse(400, "context window exceeded"))
	if !errors.Is(err, model.ErrContextOverflow) {
		t.Errorf("400+context should stay ErrContextOverflow; got: %v", err)
	}
	err = classifyHTTPError(mockResponse(401, "billing token revoked"))
	if !errors.Is(err, model.ErrInvalidRequest) {
		t.Errorf("401 should stay ErrInvalidRequest regardless of body; got: %v", err)
	}
	err = classifyHTTPError(mockResponse(500, "billing service unavailable"))
	if !errors.Is(err, model.ErrInternal) {
		t.Errorf("500 should stay ErrInternal; got: %v", err)
	}
}
