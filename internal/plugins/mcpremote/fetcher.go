package mcpremote

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/auth"

	"tenant/internal/httplimits"
)

const codeDebounce = 800 * time.Millisecond

type authResult struct{ code, state, iss string }

var signInMu sync.Mutex

func newLazyCodeFetcher(addr string, open func(string) error, label string) auth.AuthorizationCodeFetcher {
	return func(ctx context.Context, args *auth.AuthorizationArgs) (*auth.AuthorizationResult, error) {
		signInMu.Lock()
		defer signInMu.Unlock()
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		fetch, stop, err := newCodeFetcher(addr, open, label)
		if err != nil {
			return nil, err
		}
		defer stop()
		return fetch(ctx, args)
	}
}

func newCodeFetcher(addr string, open func(string) error, label string) (auth.AuthorizationCodeFetcher, func(), error) {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, nil, fmt.Errorf("mcpremote: bind callback %s: %w (is the port free?)", addr, err)
	}
	results := make(chan authResult, 8)
	mux := http.NewServeMux()
	mux.HandleFunc("/callback", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if e := q.Get("error"); e != "" {
			http.Error(w, "authorization denied: "+e, http.StatusBadRequest)
			return
		}
		if code := q.Get("code"); code != "" {
			select {
			case results <- authResult{code: code, state: q.Get("state"), iss: q.Get("iss")}:
			default:
			}
		}
		_, _ = w.Write([]byte("Connected. You can close this tab and return to Tenant."))
	})
	srv := &http.Server{Handler: mux}
	httplimits.Configure(srv)
	go func() {
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			_ = err
		}
	}()

	fetcher := func(ctx context.Context, args *auth.AuthorizationArgs) (*auth.AuthorizationResult, error) {
		want := stateFromURL(args.URL)
		if open == nil || open(args.URL) != nil {
			SignInURL.Log(WithServerLog(ctx, label), "server", label, "url", args.URL)
		}
		res, err := awaitCode(ctx, results, want, codeDebounce)
		if err != nil {
			return nil, err
		}
		return &auth.AuthorizationResult{Code: res.code, State: res.state, Iss: res.iss}, nil
	}
	return fetcher, func() { _ = srv.Close() }, nil
}

func awaitCode(ctx context.Context, results <-chan authResult, want string, debounce time.Duration) (authResult, error) {
	matches := func(r authResult) bool { return want == "" || r.state == want }

	var chosen authResult
	for {
		select {
		case r := <-results:
			if matches(r) {
				chosen = r
				goto debounceLoop
			}
		case <-ctx.Done():
			return authResult{}, ctx.Err()
		}
	}

debounceLoop:
	timer := time.NewTimer(debounce)
	defer timer.Stop()
	for {
		select {
		case r := <-results:
			if matches(r) {
				chosen = r
			}
			if !timer.Stop() {
				<-timer.C
			}
			timer.Reset(debounce)
		case <-timer.C:
			return chosen, nil
		case <-ctx.Done():
			return chosen, nil
		}
	}
}

func stateFromURL(rawURL string) string {
	u, err := url.Parse(rawURL)
	if err != nil {
		return ""
	}
	return u.Query().Get("state")
}
