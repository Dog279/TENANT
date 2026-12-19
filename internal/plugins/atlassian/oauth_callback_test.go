package atlassian

import (
	"context"
	"net"
	"net/http"
	"testing"
	"time"
)

func TestAwaitCallback_IgnoresForeignState(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	type res struct {
		code string
		err  error
	}
	out := make(chan res, 1)
	go func() {
		code, err := awaitCallbackOn(ctx, ln, "the-real-state", "https://auth.example/authorize", func(string) error { return nil })
		out <- res{code, err}
	}()
	hit := func(q string) int {
		resp, err := http.Get("http://" + addr + "/callback?" + q)
		if err != nil {
			t.Fatalf("%s: %v", q, err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	for _, q := range []string{"state=forged&code=x", "error=access_denied", "state=forged&error=access_denied", "code=x"} {
		if code := hit(q); code != http.StatusBadRequest {
			t.Errorf("%s: %d, want 400", q, code)
		}
	}
	select {
	case r := <-out:
		t.Fatalf("a forged callback ended the sign-in: %+v", r)
	case <-time.After(200 * time.Millisecond):
	}
	if code := hit("state=the-real-state&code=the-code"); code != http.StatusOK {
		t.Errorf("the real callback: %d, want 200", code)
	}
	if r := <-out; r.err != nil || r.code != "the-code" {
		t.Fatalf("the real callback: %+v", r)
	}
}
