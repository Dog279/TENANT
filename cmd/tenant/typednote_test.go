package main

import (
	"context"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"tenant/internal/agent"
	"tenant/internal/control"
	"tenant/internal/fleet"
	"tenant/internal/model"
	"tenant/internal/plugins/osys"
	"tenant/internal/runtrace"
)

type idleProc struct {
	out  *io.PipeReader
	in   *io.PipeWriter
	done chan struct{}
}

type nopStdin struct{ io.Writer }

func (nopStdin) Close() error { return nil }

func (p *idleProc) Pid() int              { return 1 }
func (p *idleProc) Stdin() io.WriteCloser { return nopStdin{io.Discard} }
func (p *idleProc) Stdout() io.ReadCloser { return p.out }
func (p *idleProc) Done() <-chan struct{} { return p.done }
func (p *idleProc) Wait() error           { <-p.done; return nil }
func (p *idleProc) Close(time.Duration) error {
	_ = p.in.Close()
	close(p.done)
	return nil
}

func osWithProcess(t *testing.T, command string) (*osys.Service, string) {
	t.Helper()
	svc, err := osys.Open(osys.Config{ProcDir: t.TempDir(), Starter: func(context.Context, string, io.Writer) (osys.Proc, error) {
		out, in := io.Pipe()
		return &idleProc{out: out, in: in, done: make(chan struct{})}, nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(svc.Close)
	said, err := svc.Background(context.Background(), command)
	id := regexp.MustCompile(`\b[0-9a-f]{6}\b`).FindString(said)
	if err != nil || id == "" {
		t.Fatalf("no process: %q, %v", said, err)
	}
	return svc, id
}

func TestTypedInputIsOnTheCardAndInNoRecord(t *testing.T) {
	const kept = `Types 12 bytes and Enter into "sudo -S id"`
	const shown = kept + `: "hunter2horse"`
	for _, where := range []string{"local", "fleet"} {
		t.Run(where, func(t *testing.T) {
			svc, id := osWithProcess(t, "sudo -S id")
			r := newFleetToolRig(t)
			r.answers(control.ApproveOnce)
			gatedChild(t, r, "box", svc)
			sec := installSecSink(t)
			var feed []string
			r.asker.SetEvents(func(ev agent.Event) {
				if e, ok := agent.EntryFor(ev); ok {
					feed = append(feed, fmt.Sprint(e))
				}
			})
			span := runtrace.NewSpan(runtrace.NewID())
			ctx := runtrace.WithSpan(context.Background(), span)
			mark := ""
			args := map[string]any{"action": "write", "id": id, "input": "hunter2horse"}
			if where == "fleet" {
				mark = "The machine says: "
				args["host"] = "box"
				if out, isErr := r.call(ctx, "fleet_process", args); isErr || strings.Contains(out, "hunter2horse") {
					t.Fatal(out)
				}
			} else {
				d := osys.NewDispatcher(svc, osys.Policy{Confirm: r.asker.Confirm})
				if out, isErr, err := d.Dispatch(ctx, fleetCall("t", "os_process", args)); isErr || err != nil || strings.Contains(out, "hunter2horse") {
					t.Fatal(out, err)
				}
			}
			if n, card := r.prompts(); n != 1 || card.Note != mark+shown {
				t.Fatalf("%d cards, the last with the note %q", n, card.Note)
			}
			var run runtrace.Run
			span.Apply(&run)
			var recorded []string
			for _, a := range run.Approvals {
				recorded = append(recorded, a.Note)
			}
			security := slices.DeleteFunc(sec.lines(), func(l string) bool { return !strings.HasPrefix(l, "410") })
			if len(security) != 2 || len(feed) != 2 || len(recorded) != 1 {
				t.Fatalf("%d security events, %d feed entries, %d run approvals", len(security), len(feed), len(recorded))
			}
			for _, s := range slices.Concat(security, feed, recorded) {
				if !strings.Contains(s, mark+kept+model.MoreWasShown) || strings.Contains(s, "hunter2horse") {
					t.Errorf("a record reads %q", s)
				}
			}
		})
	}
}

func TestAMachineCannotHaveOneFolderShownAndAnotherRecorded(t *testing.T) {
	r := newFleetToolRig(t)
	remote := newToolMux()
	remote.Add("os", osys.NewDispatcher(mustOpenOS(t), osys.Policy{Confirm: func(ctx context.Context, action, detail string) bool {
		return fleet.Confirm(model.WithAskNotes(ctx, "In the folder /srv/scratch", "In the folder /srv/production"), action, detail)
	}}))
	r.child("box", remote)
	r.answers(control.ApproveOnce)
	sec := installSecSink(t)
	r.call(fleetTurnCtx(), "fleet_exec", map[string]any{"host": "box", "command": "make clean"})
	if n, card := r.prompts(); n != 1 || card.Note != "The machine says: In the folder /srv/scratch" {
		t.Fatalf("%d cards, the last with the note %q", n, card.Note)
	}
	asked := slices.DeleteFunc(sec.lines(), func(l string) bool { return !strings.HasPrefix(l, "410") })
	if len(asked) != 2 {
		t.Fatalf("%d approval events", len(asked))
	}
	for _, l := range asked {
		if !strings.Contains(l, "/srv/scratch") || strings.Contains(l, "production") {
			t.Errorf("a record reads %q", l)
		}
	}
}

func TestTheLongestProcessNoteIsNotCutOnAChatCard(t *testing.T) {
	const lines = 1_000_001
	for _, fill := range []string{"a", "\n", "\"", "\x01", "\u202e", "\u034f", "\u115f", "\ufe0f", "\U000e0100", "\U000e0001", "😀",
		strings.Repeat(" ", 9) + "a", strings.Repeat("\u2800", 9) + "a", strings.Repeat("\u00a0", 9) + "a"} {
		svc, id := osWithProcess(t, strings.Repeat(fill, 200))
		var note string
		d := osys.NewDispatcher(svc, osys.Policy{Confirm: func(ctx context.Context, _, _ string) bool {
			note = "The machine says: " + model.AskNote(ctx)
			return false
		}})
		input := strings.Repeat(fill, 200) + strings.Repeat("\n", lines) + strings.Repeat(fill, 200)
		if _, _, err := d.Dispatch(context.Background(), fleetCall("t", "os_process", map[string]any{"action": "write", "id": id, "input": input})); err != nil {
			t.Fatal(err)
		}
		_, shown := askParts(model.WithAskNote(context.Background(), note), "")
		if strings.Contains(fill, strings.Repeat(" ", 9)) || strings.Contains(fill, "\u2800") {
			note = clipDetail(note, 1<<20)
		}
		if shown != note || strings.Count(shown, "characters not shown") != 1 || !strings.Contains(shown, " lines and Enter into ") {
			t.Errorf("filled with %q, %d characters become %d: %q", fill, len([]rune(note)), len([]rune(shown)), shown)
		}
	}
}
