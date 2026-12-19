package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"time"

	"tenant/internal/agent"
)

const stopNotice = "I was stopped mid-task by a system shutdown or restart. Say `continue` when I'm back."

type interruptedTurn struct {
	Surface   string    `json:"surface"`
	Channel   string    `json:"channel"`
	InboundID string    `json:"inbound_id"`
	Excerpt   string    `json:"excerpt"`
	ToolsRun  int       `json:"tools_run"`
	At        time.Time `json:"at"`
}

type sendFunc = func(ctx context.Context, channel, text string) error

var interruptedMu sync.Mutex

func interruptedPath(dataDir string) string { return filepath.Join(dataDir, "interrupted.json") }

func newInterrupted(surface, channel, inboundID, text string, res *agent.TurnResult) interruptedTurn {
	if r := []rune(text); len(r) > 120 {
		text = string(r[:120])
	}
	e := interruptedTurn{Surface: surface, Channel: channel, InboundID: inboundID, Excerpt: text, At: time.Now().UTC()}
	if res != nil {
		e.ToolsRun = len(res.ToolTrace)
	}
	return e
}

func recordInterrupted(dataDir string, e interruptedTurn) error {
	if dataDir == "" {
		return nil
	}
	interruptedMu.Lock()
	defer interruptedMu.Unlock()
	entries, err := readInterrupted(dataDir)
	if err != nil {
		entries = nil
	}
	return writeInterrupted(dataDir, append(entries, e))
}

func readInterrupted(dataDir string) ([]interruptedTurn, error) {
	b, err := os.ReadFile(interruptedPath(dataDir))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var entries []interruptedTurn
	if err := json.Unmarshal(b, &entries); err != nil {
		return nil, fmt.Errorf("%s: %w", interruptedPath(dataDir), err)
	}
	return entries, nil
}

func writeInterrupted(dataDir string, entries []interruptedTurn) error {
	if len(entries) == 0 {
		err := os.Remove(interruptedPath(dataDir))
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return err
	}
	b, err := json.MarshalIndent(entries, "", "  ")
	if err != nil {
		return err
	}
	return atomicWrite(interruptedPath(dataDir), b)
}

func resumeInterrupted(dataDir string, send map[string]sendFunc, notify func(string)) {
	interruptedMu.Lock()
	defer interruptedMu.Unlock()
	entries, err := readInterrupted(dataDir)
	if err != nil {
		notify("interrupted turns: " + err.Error() + " — the record is dropped; the archive has the turns")
		_ = os.Remove(interruptedPath(dataDir))
		return
	}
	var kept []interruptedTurn
	for _, e := range entries {
		text := fmt.Sprintf("I was stopped at %s while %q (%d tool calls had run). Tell me to continue.",
			e.At.Local().Format("15:04 on Jan 2"), e.Excerpt, e.ToolsRun)
		var serr error
		if fn := send[e.Surface]; fn == nil {
			serr = errors.New("no " + e.Surface + " relay")
		} else {
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			serr = fn(ctx, e.Channel, text)
			cancel()
		}
		if serr != nil {
			kept = append(kept, e)
			notify(fmt.Sprintf("interrupted turn from %s: not reported (%v); kept for the next start", e.Surface, serr))
			continue
		}
		notify(fmt.Sprintf("interrupted turn from %s: the operator was told to continue it", e.Surface))
	}
	if err := writeInterrupted(dataDir, kept); err != nil {
		notify("interrupted turns: " + err.Error())
	}
}
