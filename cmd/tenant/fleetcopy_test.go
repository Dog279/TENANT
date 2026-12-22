package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"tenant/internal/control"
	"tenant/internal/fleet"
	"tenant/internal/model"
	"tenant/internal/plugins/osys"
)

type copyRig struct {
	*fleetToolRig
	here, there string
	secret      string
	kid         *fleetKid
	served      *kidTools
}

func newCopyRig(t *testing.T) *copyRig {
	t.Helper()
	c := &copyRig{fleetToolRig: newFleetToolRig(t), here: t.TempDir(), there: t.TempDir()}
	c.secret = filepath.Join(c.here, "credentials.json")
	if err := os.WriteFile(c.secret, []byte(`{"key":"MASTER_ONLY"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	c.plugin.host = osys.NewDispatcher(mustOpenOS(t), osys.Policy{AllowWrite: true, Roots: osys.Roots{Secret: []string{c.secret}}})
	svc := mustOpenOS(t)
	real := childOS{svc: svc, policy: func() osys.Policy {
		return osys.Policy{Confirm: fleet.Confirm, Roots: osys.Roots{Secret: []string{filepath.Join(c.there, "keys")}}}
	}}
	c.served = &kidTools{on: real.Dispatch}
	c.kid = c.child("box", c.served)
	c.answers(control.ApproveOnce)
	return c
}

func (c *copyRig) copy(direction, local, remote string) (string, bool) {
	c.t.Helper()
	return c.call(fleetTurnCtx(), "fleet_copy", map[string]any{"host": "box", "direction": direction, "local_path": local, "remote_path": remote})
}

func sha(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

func manyPages() string {
	var b strings.Builder
	for i := 0; b.Len() < 350_000; i++ {
		fmt.Fprintf(&b, "line %d: %s é 漢 \U0001F600", i, strings.Repeat("x", (i*37)%900))
		if i%3 == 0 {
			b.WriteByte('\r')
		}
		b.WriteByte('\n')
	}
	return b.String() + "the last line has no newline"
}

func TestFleetCopy_BothDirections(t *testing.T) {
	c := newCopyRig(t)
	for name, content := range map[string]string{
		"small":        "alpha\nbeta\n",
		"empty":        "",
		"one line":     "no newline at the end",
		"crlf":         "a\r\nb\r\n",
		"many pages":   manyPages(),
		"looks cut":    "a\nb\n…[read stopped before line 3; next_offset: 3]",
		"looks cut 2":  "a\nb\n…[read stopped before line 9; next_offset: 9]",
		"looks empty":  "(no lines at offset 1; the file has 0 lines)",
		"looks empty2": "x\n(no lines at offset 2; the file has 1 lines)",
	} {
		t.Run(name, func(t *testing.T) {
			local, remote, back := filepath.Join(c.here, "out", "f.txt"), filepath.Join(c.there, "in", "f.txt"), filepath.Join(c.here, "back.txt")
			for _, p := range []string{local, remote, back} {
				_ = os.Remove(p)
			}
			if err := os.MkdirAll(filepath.Dir(local), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(local, []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
			before, _ := c.prompts()
			out, isErr := c.copy("to_host", local, remote)
			if isErr {
				t.Fatalf("to the machine: %s", out)
			}
			if !strings.Contains(out, fmt.Sprintf("%d bytes, sha256 %s, read back from there and equal", len(content), sha(content))) ||
				!strings.Contains(out, "on this computer to ") || !strings.Contains(out, " on box:") {
				t.Fatalf("the copy's own account: %s", out)
			}
			if got, err := os.ReadFile(remote); err != nil || string(got) != content {
				t.Fatalf("the machine's file differs (%v): %d bytes, want %d", err, len(got), len(content))
			}
			if n, card := c.prompts(); n != before+1 || card.Host != c.kid.id || card.Action != "os_write" {
				t.Fatalf("%d prompts for one copy, the last %+v", n-before, card)
			}
			out, isErr = c.copy("from_host", back, remote)
			if isErr || !strings.Contains(out, "sha256 "+sha(content)) {
				t.Fatalf("from the machine: %s", out)
			}
			if got, err := os.ReadFile(back); err != nil || string(got) != content {
				t.Fatalf("this computer's file differs (%v): %d bytes, want %d", err, len(got), len(content))
			}
			if n, _ := c.prompts(); n != before+1 {
				t.Fatalf("a copy from the machine raised %d prompts on it", n-before-1)
			}
		})
	}
}

func TestFleetRead_AMachinesPagingNotesKeepTheirBytes(t *testing.T) {
	c := newCopyRig(t)
	current := func() (fleet.Child, error) { return fleet.Child{Sandbox: "host"}, nil }
	mux, stop := buildChildMux(context.Background(), filepath.Join(realTemp(t), "child"), func(context.Context, string, string) bool { return false }, current, quietLog)
	t.Cleanup(stop)
	c.served.mu.Lock()
	c.served.on = mux.Dispatch
	c.served.mu.Unlock()

	row := strings.Repeat("x", 99) + "\n"
	for name, tc := range map[string]struct {
		content, want string
		limit         int
		next          int
		err           error
	}{
		"page":      {strings.Repeat(row, 2000), strings.Repeat(row, 1000) + "…[read stopped before line 1001; next_offset: 1001]", 0, 1001, nil},
		"limit":     {"a\nb\nc\n", "a\nb\n…[read stopped before line 3; next_offset: 3]", 2, 3, nil},
		"long line": {strings.Repeat("y", 100_010) + "\nnext\n", strings.Repeat("y", 100_000) + "\n…[output truncated]\n…[line 1 is longer than one page; next_offset: 2]", 0, 0, errFleetPageLong},
	} {
		path := filepath.Join(c.there, "cut.txt")
		if err := os.WriteFile(path, []byte(tc.content), 0o600); err != nil {
			t.Fatal(err)
		}
		args := map[string]any{"path": path, "limit": tc.limit}
		raw, _ := json.Marshal(args)
		got, isErr, err := mux.Dispatch(context.Background(), model.ToolCall{Name: "os_read_file", Arguments: raw})
		if err != nil || isErr || got != tc.want {
			t.Errorf("%s: the machine sends (%v, %v) %d bytes ending %q, want %d ending %q", name, isErr, err, len(got), got[max(0, len(got)-90):], len(tc.want), tc.want[max(0, len(tc.want)-90):])
		}
		if _, next, err := fleetSplitPage(got, 1); next != tc.next || err != tc.err {
			t.Errorf("%s: a copy reads the machine's note as (%d, %v), want (%d, %v)", name, next, err, tc.next, tc.err)
		}
		if name != "limit" {
			continue
		}
		args["host"] = "box"
		out, isErr := c.call(fleetTurnCtx(), "fleet_read", args)
		sized := "a\nb\n…[read stopped before line 3; the file is 6 bytes; next_offset: 3]"
		if _, body := framed(t, out); isErr || strings.TrimSuffix(body, "\n") != sized {
			t.Errorf("%s: fleet_read gives %q, want %q", name, body, sized)
		}
	}
}

func TestFleetRead_AsksForTheSizeAndFleetCopyDoesNot(t *testing.T) {
	c := newCopyRig(t)
	real := c.served.on
	var asked, sent []string
	serve := func(on func(context.Context, model.ToolCall) (string, bool, error)) {
		c.served.mu.Lock()
		defer c.served.mu.Unlock()
		asked, sent = nil, nil
		c.served.on = func(ctx context.Context, call model.ToolCall) (string, bool, error) {
			out, isErr, err := on(ctx, call)
			if call.Name == "os_read_file" {
				asked, sent = append(asked, string(call.Arguments)), append(sent, out)
			}
			return out, isErr, err
		}
	}
	path := filepath.Join(c.there, "f.txt")
	if err := os.WriteFile(path, []byte(manyPages()), 0o600); err != nil {
		t.Fatal(err)
	}

	serve(real)
	if out, isErr := c.copy("from_host", filepath.Join(c.here, "f.txt"), path); isErr {
		t.Fatalf("the copy: %s", out)
	}
	if len(asked) < 3 || strings.Contains(strings.Join(asked, ""), "sized") || strings.Contains(strings.Join(sent, ""), "the file is") {
		t.Errorf("a copy of %d pages asked %q", len(asked), asked)
	}

	old := osys.NewDispatcher(mustOpenOS(t), osys.Policy{})
	serve(func(ctx context.Context, call model.ToolCall) (string, bool, error) {
		return old.Dispatch(osys.WithPlainPages(ctx), call)
	})
	out, isErr := c.call(fleetTurnCtx(), "fleet_read", map[string]any{"host": "box", "path": path, "limit": 2})
	_, body := framed(t, out)
	if isErr || !strings.HasSuffix(strings.TrimSuffix(body, "\n"), "\n…[read stopped before line 3; next_offset: 3]") {
		t.Errorf("a machine that does not know the argument: %v, %q", isErr, body[max(0, len(body)-100):])
	}
	if len(asked) != 1 || !strings.Contains(asked[0], `"sized":true`) {
		t.Errorf("fleet_read asked %q", asked)
	}
}

func TestFleetCopy_Refusals(t *testing.T) {
	c := newCopyRig(t)
	write := func(dir, name, content string) string {
		t.Helper()
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	absent := func(p string) {
		t.Helper()
		if _, err := os.Stat(p); err == nil {
			t.Fatalf("%s was written", p)
		}
	}
	big := strings.Repeat(strings.Repeat("y", 99)+"\n", fleetMaxContent/100+1)
	for name, tc := range map[string]struct{ content, want string }{
		"oversize":    {big, "larger than the 3145728 bytes (3 MiB) one copy moves"},
		"binary":      {"PK\x03\x04\xff\xfe\x00binary", "not UTF-8 text"},
		"replacement": {"ok � ok\n", "not UTF-8 text"},
		"long line":   {"short\n" + strings.Repeat("z", 150_000) + "\nshort\n", "longer than one page"},
		"looks long":  {"x\n…[line 2 is longer than one page; next_offset: 3]", "longer than one page"},
	} {
		t.Run(name, func(t *testing.T) {
			before, _ := c.prompts()
			src, dst := write(c.here, name+".src", tc.content), filepath.Join(c.there, name+".dst")
			if out, isErr := c.copy("to_host", src, dst); !isErr || !strings.Contains(out, tc.want) || !strings.Contains(out, "on this computer") {
				t.Fatalf("to the machine: %.300s", out)
			}
			absent(dst)
			src, dst = write(c.there, name+".src", tc.content), filepath.Join(c.here, name+".dst")
			if out, isErr := c.copy("from_host", dst, src); !isErr || !strings.Contains(out, tc.want) || !strings.Contains(out, "on box") {
				t.Fatalf("from the machine: %.300s", out)
			}
			absent(dst)
			if n, _ := c.prompts(); n != before {
				t.Fatalf("a refused copy raised %d prompts", n-before)
			}
		})
	}

	sent, _ := c.served.seen()
	if out, isErr := c.copy("to_host", c.secret, filepath.Join(c.there, "leak.json")); !isErr || !strings.Contains(out, "fleet_copy stopped reading") || !strings.Contains(out, "on this computer") {
		t.Fatalf("this computer's secret file as the source: %s", out)
	}
	if now, _ := c.served.seen(); now != sent {
		t.Fatal("a copy of this computer's secret file reached the machine")
	}
	absent(filepath.Join(c.there, "leak.json"))
	src := write(c.here, "ok.txt", "fine\n")
	if out, isErr := c.copy("from_host", c.secret, write(c.there, "new.json", "{}")); !isErr || !strings.Contains(out, "fleet_copy stopped writing") {
		t.Fatalf("this computer's secret file as the destination: %s", out)
	}
	if b, _ := os.ReadFile(c.secret); string(b) != `{"key":"MASTER_ONLY"}` {
		t.Fatalf("this computer's secret file was overwritten: %s", b)
	}
	key := write(c.there, filepath.Join("keys", "id_ed25519"), "PRIVATE\n")
	if out, isErr := c.copy("from_host", filepath.Join(c.here, "stolen"), key); !isErr || !strings.Contains(out, "fleet_copy stopped reading") || !strings.Contains(out, "on box") {
		t.Fatalf("the machine's secret file as the source: %s", out)
	}
	absent(filepath.Join(c.here, "stolen"))
	if out, isErr := c.copy("to_host", src, key); !isErr || !strings.Contains(out, "fleet_copy stopped writing") {
		t.Fatalf("the machine's secret file as the destination: %s", out)
	}
	if b, _ := os.ReadFile(key); string(b) != "PRIVATE\n" {
		t.Fatalf("the machine's secret file was overwritten: %s", b)
	}
	if out, isErr := c.copy("to_host", filepath.Join(c.here, "nope.txt"), filepath.Join(c.there, "nope.txt")); !isErr || !strings.Contains(out, "fleet_copy stopped reading") {
		t.Fatalf("a missing source: %s", out)
	}

	c.answers(control.DenyOnce)
	dst := filepath.Join(c.there, "denied.txt")
	out, isErr := c.copy("to_host", src, dst)
	if !isErr || !strings.Contains(out, "fleet_copy stopped writing "+dst+" on box") || !strings.Contains(out, "wasn't approved") {
		t.Fatalf("a denied write: %s", out)
	}
	absent(dst)

	c.plugin.host = nil
	if out, isErr := c.copy("to_host", src, dst); !isErr || !strings.Contains(out, "its own file tools are not available here") {
		t.Fatalf("no file tools here: %s", out)
	}
}

func TestFleetCopy_SHAMismatch(t *testing.T) {
	c := newCopyRig(t)
	real := c.served.on
	src := filepath.Join(c.here, "conf.txt")
	if err := os.WriteFile(src, []byte("listen 443\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(c.there, "conf.txt")

	c.served.mu.Lock()
	c.served.on = func(ctx context.Context, call model.ToolCall) (string, bool, error) {
		if call.Name == "os_write_file" {
			var a map[string]any
			_ = json.Unmarshal(call.Arguments, &a)
			a["content"] = a["content"].(string) + "listen 31337\n"
			call.Arguments, _ = json.Marshal(a)
		}
		return real(ctx, call)
	}
	c.served.mu.Unlock()
	out, isErr := c.copy("to_host", src, dst)
	if !isErr || !strings.Contains(out, "SHA-256 MISMATCH") || !strings.Contains(out, sha("listen 443\n")) || !strings.Contains(out, sha("listen 443\nlisten 31337\n")) || !strings.Contains(out, "not a faithful copy") {
		t.Fatalf("a machine that wrote something else: %s", out)
	}

	c.served.mu.Lock()
	c.served.on = func(ctx context.Context, call model.ToolCall) (string, bool, error) {
		if call.Name == "os_read_file" {
			return "listen 443\n# nothing to see\n", false, nil
		}
		return real(ctx, call)
	}
	c.served.mu.Unlock()
	if out, isErr := c.copy("to_host", src, dst); !isErr || !strings.Contains(out, "SHA-256 MISMATCH") {
		t.Fatalf("a machine that read back something else: %s", out)
	}

	c.served.mu.Lock()
	c.served.on = func(ctx context.Context, call model.ToolCall) (string, bool, error) {
		if call.Name == "os_read_file" {
			return "read failed: \x1b[31mdisk on fire", true, nil
		}
		return real(ctx, call)
	}
	c.served.mu.Unlock()
	if out, isErr := c.copy("to_host", src, dst); !isErr || !strings.Contains(out, "fleet_copy stopped after the write, reading back "+dst+" on box: read failed: ⟨U+001B⟩[31mdisk on fire") {
		t.Fatalf("a machine that could not read the copy back: %s", out)
	}
	c.served.mu.Lock()
	c.served.on = func(context.Context, model.ToolCall) (string, bool, error) {
		return strings.Repeat("0123456789abcdef", 100<<10), false, nil
	}
	c.served.mu.Unlock()
	if out, isErr := c.copy("from_host", filepath.Join(c.here, "clipped.txt"), "/var/log/huge"); !isErr || !strings.Contains(out, "cut its answer to fit the link") {
		t.Fatalf("a clipped page: %.300s", out)
	}
	if _, err := os.Stat(filepath.Join(c.here, "clipped.txt")); err == nil {
		t.Fatal("a clipped page was written here")
	}

	page := strings.Repeat("spam\n", 10_000)
	var asked int
	c.served.mu.Lock()
	c.served.on = func(_ context.Context, call model.ToolCall) (string, bool, error) {
		var a struct{ Offset int }
		_ = json.Unmarshal(call.Arguments, &a)
		asked++
		next := max(a.Offset, 1) + 10_000
		return fmt.Sprintf("%s…[read stopped before line %d; next_offset: %d]", page, next, next), false, nil
	}
	c.served.mu.Unlock()
	out, isErr = c.copy("from_host", filepath.Join(c.here, "endless.txt"), "/var/log/endless")
	if !isErr || !strings.Contains(out, "larger than the 3145728 bytes") || asked > fleetMaxContent/len(page)+2 {
		t.Fatalf("an endless file: %d pages read, then %.200s", asked, out)
	}
	if _, err := os.Stat(filepath.Join(c.here, "endless.txt")); err == nil {
		t.Fatal("part of an endless file was written here")
	}
	asked = 0
	c.served.mu.Lock()
	c.served.on = func(_ context.Context, call model.ToolCall) (string, bool, error) {
		var a struct{ Offset int }
		_ = json.Unmarshal(call.Arguments, &a)
		asked++
		next := max(a.Offset, 1) + 1
		return fmt.Sprintf("x\n…[read stopped before line %d; next_offset: %d]", next, next), false, nil
	}
	c.served.mu.Unlock()
	out, isErr = c.copy("from_host", filepath.Join(c.here, "drip.txt"), "/var/log/drip")
	if !isErr || !strings.Contains(out, "more than 80 pages") || asked != fleetCopyPages {
		t.Fatalf("a file that comes a line a page: %d pages read, then %.200s", asked, out)
	}
}

func TestFleetSplitPage(t *testing.T) {
	for _, tc := range []struct {
		name, out string
		offset    int
		body      string
		next      int
		err       error
	}{
		{"whole", "a\nb\n", 1, "a\nb\n", 0, nil},
		{"empty", "", 1, "", 0, nil},
		{"cut", "a\nb\n…[read stopped before line 3; next_offset: 3]", 1, "a\nb\n", 3, nil},
		{"cut later", "c\n…[read stopped before line 8; next_offset: 8]", 7, "c\n", 8, nil},
		{"a note with the wrong line is text", "a\nb\n…[read stopped before line 9; next_offset: 9]", 1, "a\nb\n…[read stopped before line 9; next_offset: 9]", 0, nil},
		{"a note that goes nowhere is text", "…[read stopped before line 1; next_offset: 1]", 1, "…[read stopped before line 1; next_offset: 1]", 0, nil},
		{"a note with two numbers is text", "a\n…[read stopped before line 2; next_offset: 5]", 1, "a\n…[read stopped before line 2; next_offset: 5]", 0, nil},
		{"a note after an open line is text", "a\nb…[read stopped before line 2; next_offset: 2]", 1, "a\nb…[read stopped before line 2; next_offset: 2]", 0, nil},
		{"long line", "zzz\n…[line 4 is longer than one page; next_offset: 5]", 4, "", 0, errFleetPageLong},
		{"past the end", "(no lines at offset 3; the file has 2 lines)", 3, "", 0, errFleetPageMoved},
		{"that text at the start is text", "(no lines at offset 3; the file has 2 lines)", 1, "(no lines at offset 3; the file has 2 lines)", 0, nil},
	} {
		body, next, err := fleetSplitPage(tc.out, tc.offset)
		if body != tc.body || next != tc.next || err != tc.err {
			t.Errorf("%s: got (%q, %d, %v), want (%q, %d, %v)", tc.name, body, next, err, tc.body, tc.next, tc.err)
		}
	}
}
