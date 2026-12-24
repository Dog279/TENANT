package fleet

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"tenant/internal/model"
)

const pausedFileName = "child-paused"

func PausedPath(dir string) string { return filepath.Join(dir, pausedFileName) }

func Paused(dir string) bool {
	_, err := os.Lstat(PausedPath(dir))
	return !errors.Is(err, fs.ErrNotExist)
}

func SetPaused(dir string, paused bool) error {
	if paused {
		if err := writePrivate(PausedPath(dir), []byte(time.Now().UTC().Format(time.RFC3339)+"\n")); err != nil {
			return fmt.Errorf("fleet: pause: %w", err)
		}
		return nil
	}
	if err := os.Remove(PausedPath(dir)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("fleet: resume: %w", err)
	}
	return nil
}

type Gate struct {
	dir      string
	file     *ChildFile
	audit    *AuditLog
	commands func(action string) bool
	ask      func(ctx context.Context, action, detail string) bool
	Fit      func(ctx context.Context, picture []byte, most int) ([]byte, error)
	fitting  sync.Mutex
}

func NewGate(dir string, audit *AuditLog, runsCommand func(action string) bool) *Gate {
	return &Gate{dir: dir, file: OpenChild(ChildPath(dir)), audit: audit, commands: runsCommand, ask: Confirm}
}

func (g *Gate) Current() (Child, error) { return g.file.Current() }

func (g *Gate) state() (cur Child, why, text string) {
	if Paused(g.dir) {
		return Child{}, "paused", "fleet: this machine is paused on the machine itself (`tenant child resume` there)"
	}
	cur, err := g.file.Current()
	if err != nil {
		return Child{}, "child.json cannot be read", "fleet: this machine serves nothing while its child.json cannot be read: " + err.Error()
	}
	return cur, "", ""
}

type gateKey struct{}

type gatedCall struct {
	mu      sync.Mutex
	asked   []AuditAsk
	more    int
	allowed bool
	made    int
	raw     [][]byte
}

func (c *gatedCall) picture(data []byte, _ string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.made++
	if len(c.raw) < maxPictures {
		c.raw = append(c.raw, data)
	}
}

func (c *gatedCall) pictures() ([][]byte, int, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.raw, c.made, c.allowed
}

func (c *gatedCall) add(a AuditAsk) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.allowed = c.allowed || a.Answer == AskAllowed
	if len(c.asked) >= maxAuditAsks {
		c.more++
		return
	}
	c.asked = append(c.asked, a)
}

func (c *gatedCall) taken() ([]AuditAsk, int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.asked), c.more
}

func (g *Gate) Confirm(ctx context.Context, action, detail string) bool {
	ask := AuditAsk{Answer: AskRefused}
	ask.Action, _ = cut(action, maxToolLen)
	cur, why, _ := g.state()
	serving := why == ""
	runs := !serving || g.commands == nil || g.commands(action)
	allowed := false
	_, long := cut(detail, maxDetailLen)
	switch m := leaveToMaster(serving, cur.Ceiling, runs); {
	case m != nil && long:
		ask.Why = tooLongToAsk
	case m != nil:
		allowed = gateAnswer(m, g.ask(ctx, action, detail))
		if ask.Answer = AskDenied; allowed {
			ask.Answer = AskAllowed
		}
	case !serving:
		ask.Why = why
	default:
		ask.Why = "ceiling " + string(cur.Ceiling)
	}
	if c, _ := ctx.Value(gateKey{}).(*gatedCall); c != nil {
		c.add(ask)
	}
	return allowed
}

func (g *Gate) Tools(t Tools) Tools { return gated{g, t} }

type gated struct {
	g *Gate
	t Tools
}

func (s gated) All() []model.ToolSpec {
	all := s.t.All()
	out := make([]model.ToolSpec, 0, len(all))
	cur, why, _ := s.g.state()
	if why != "" {
		return out
	}
	for _, spec := range all {
		if cur.Serves(spec.Name) {
			out = append(out, spec)
		}
	}
	return out
}

func (s gated) Dispatch(ctx context.Context, call model.ToolCall) (string, bool, error) {
	g := s.g
	said := auditArgs(call)
	args, _ := cut(string(said), maxAuditArgs)
	hash, err := g.record(AuditRecord{Event: AuditCall, Call: call.ID, Tool: call.Name, By: calledBy(ctx),
		Args: args, ArgsSHA256: sha256Hex(said)})
	if err != nil {
		return "fleet: this machine could not write its audit record, so it did not run the call: " + err.Error(), true, nil
	}
	setAudit(ctx, hash)

	done := AuditRecord{Event: AuditDone, Call: call.ID, Tool: call.Name, By: calledBy(ctx), Outcome: AuditRefused}
	var text string
	switch cur, why, say := g.state(); {
	case why != "":
		done.Note, text = why, say
	case !cur.Serves(call.Name):
		done.Note = "not served"
		text = "fleet: this machine does not serve " + call.Name + ": its child.json lists the only tools it does"
	default:
		c := &gatedCall{}
		var failed bool
		tctx := model.WithImageSink(context.WithValue(ctx, gateKey{}, c), c.picture)
		text, failed = s.run(tctx, call)
		done.Asked, done.AskedMore = c.taken()
		text += refusals(done.Asked)
		done.Outcome = AuditError
		if !failed {
			text, done.Outcome, done.Note = g.withPictures(ctx, c, text)
		}
	}
	done.ResultSHA256, done.ResultBytes = sha256Hex([]byte(text)), len(text)
	if hash, err := g.record(done); err == nil {
		setAudit(ctx, hash)
	} else {
		text += "\n[fleet: this call ran, but how it ended could not be written to this machine's audit log: " + err.Error() + "]"
	}
	return text, done.Outcome != AuditOK, nil
}

var typedArg = map[string]string{"os_process": "input", "web_fill": "value", "desktop_type": "text"}

func auditArgs(call model.ToolCall) []byte {
	secret, types := typedArg[call.Name]
	if !types || len(call.Arguments) == 0 {
		return call.Arguments
	}
	var args map[string]json.RawMessage
	if json.Unmarshal(call.Arguments, &args) != nil {
		return fmt.Appendf(nil, "[not valid JSON, %d bytes]", len(call.Arguments))
	}
	typed := false
	for k, v := range args {
		if strings.EqualFold(k, secret) {
			size, text := len(v), ""
			if json.Unmarshal(v, &text) == nil {
				size = len(text)
			}
			args[k], typed = fmt.Appendf(nil, `"[not kept, %d bytes]"`, size), true
		}
	}
	if b, err := json.Marshal(args); typed && err == nil {
		return b
	}
	return call.Arguments
}

func (s gated) run(ctx context.Context, call model.ToolCall) (text string, failed bool) {
	defer func() {
		if r := recover(); r != nil {
			text, failed = fmt.Sprintf("fleet: the tool panicked: %v", r), true
		}
	}()
	text, failed, err := s.t.Dispatch(ctx, call)
	if err != nil {
		return err.Error(), true
	}
	return text, failed
}

func (g *Gate) record(rec AuditRecord) (string, error) {
	if g.audit == nil {
		return "", errors.New("fleet: this machine has no audit log")
	}
	return g.audit.append(rec)
}

func refusals(asked []AuditAsk) string {
	var said []string
	for _, a := range asked {
		if line := a.Action + " (" + a.Why + ")"; a.Answer == AskRefused && !slices.Contains(said, line) {
			said = append(said, line)
		}
	}
	if len(said) == 0 {
		return ""
	}
	return "\n" + RefusedByItself + strings.Join(said, ", ") + "]"
}

const (
	RefusedByItself = "[fleet: this machine refused, without asking its master: "
	RefusedByMaster = "[fleet: the master refused, without asking the operator: "
)

func calledBy(ctx context.Context) string {
	if a, _ := ctx.Value(askKey{}).(*asker); a != nil {
		return a.by
	}
	return ""
}

func setAudit(ctx context.Context, hash string) {
	if a, _ := ctx.Value(askKey{}).(*asker); a != nil {
		a.audit = hash
	}
}
