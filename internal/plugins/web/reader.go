package web

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

var readerBase = "https://r.jina.ai/"

const readerUA = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 " +
	"(KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"

var readerHTTPClient = &http.Client{Timeout: 30 * time.Second, Transport: Events.Observe(nil)}

var readerLookupIP = func(ctx context.Context, host string) ([]net.IP, error) {
	return net.DefaultResolver.LookupIP(ctx, "ip", host)
}

type ReaderActivity struct {
	Provider   string
	TargetHost string
}

func fetchViaReader(ctx context.Context, cfg Config, targetURL string) (string, error) {
	if !cfg.ReaderEnabled {
		return "", fmt.Errorf("reader disabled: explicit opt-in required")
	}
	if cfg.ReaderObserver == nil {
		return "", fmt.Errorf("reader disabled: activity observer is required")
	}
	safeURL, targetHost, err := validateReaderTarget(ctx, targetURL)
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, readerBase+safeURL, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", readerUA)
	req.Header.Set("Accept", "text/plain, text/markdown, */*")
	req.Header.Set("X-Return-Format", "markdown")
	if k := strings.TrimSpace(cfg.jinaKey()); k != "" {
		req.Header.Set("Authorization", "Bearer "+k)
	}
	cfg.ReaderObserver(ReaderActivity{Provider: "r.jina.ai", TargetHost: targetHost})
	resp, err := readerHTTPClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("reader HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(body)), nil
}

func validateReaderTarget(ctx context.Context, raw string) (string, string, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "", "", fmt.Errorf("reader blocked: target must be an absolute http/https URL")
	}
	if u.User != nil {
		return "", "", fmt.Errorf("reader blocked: target URL contains credentials")
	}
	if hasSensitiveReaderQuery(u.RawQuery) {
		return "", "", fmt.Errorf("reader blocked: target URL contains a signature, token, or credential query parameter")
	}

	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	if host == "" || isLocalReaderName(host) {
		return "", "", fmt.Errorf("reader blocked: target host is local or private")
	}
	if ip := net.ParseIP(host); ip != nil {
		if !isPublicReaderIP(ip) {
			return "", "", fmt.Errorf("reader blocked: target host is local or private")
		}
	} else {
		ips, lookupErr := readerLookupIP(ctx, host)
		if lookupErr != nil || len(ips) == 0 {
			return "", "", fmt.Errorf("reader blocked: target host could not be resolved safely")
		}
		for _, ip := range ips {
			if !isPublicReaderIP(ip) {
				return "", "", fmt.Errorf("reader blocked: target host resolves to local or private space")
			}
		}
	}

	u.Fragment = ""
	return u.String(), host, nil
}

func isLocalReaderName(host string) bool {
	if host == "localhost" || !strings.Contains(host, ".") {
		return true
	}
	for _, suffix := range []string{".localhost", ".local", ".internal", ".home.arpa"} {
		if strings.HasSuffix(host, suffix) {
			return true
		}
	}
	return false
}

func isPublicReaderIP(ip net.IP) bool {
	if ip == nil || !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast() {
		return false
	}
	_, cgnat, _ := net.ParseCIDR("100.64.0.0/10")
	return !cgnat.Contains(ip)
}

func hasSensitiveReaderQuery(raw string) bool {
	if raw == "" {
		return false
	}
	values, err := url.ParseQuery(raw)
	if err != nil {
		return true
	}
	for name := range values {
		lower := strings.ToLower(strings.TrimSpace(name))
		if strings.HasPrefix(lower, "x-amz-") || strings.HasPrefix(lower, "x-goog-") || strings.HasPrefix(lower, "x-ms-") {
			return true
		}
		normalized := strings.NewReplacer("-", "_", ".", "_", "[", "_", "]", "_").Replace(lower)
		for _, part := range strings.FieldsFunc(normalized, func(r rune) bool { return r == '_' }) {
			switch part {
			case "sig", "signature", "token", "jwt", "key", "secret", "password", "passwd", "credential", "credentials", "auth", "authorization", "bearer", "session", "sessionid", "ticket":
				return true
			}
		}
		switch normalized {
		case "apikey", "accesstoken", "refreshtoken", "idtoken", "clientsecret", "keypairid":
			return true
		}
	}
	return false
}

var blockPhrases = []string{
	"verify you are human", "are you a robot", "checking your browser",
	"just a moment", "enable javascript", "please enable js",
	"access denied", "attention required", "unusual traffic",
	"captcha", "cf-browser-verification", "ddos protection",
}

func looksBlocked(txt string) bool {
	t := strings.TrimSpace(txt)
	if t == "" {
		return true
	}
	low := strings.ToLower(t)
	for _, p := range blockPhrases {
		if strings.Contains(low, p) {
			return true
		}
	}
	return false
}
