package main

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"tenant/internal/agent"
	"tenant/internal/attach"
	"tenant/internal/cmdreg"
	"tenant/internal/dashboard"
	"tenant/internal/memory/episodic"
	"tenant/internal/model"
)

const (
	maxChatImages    = 8
	chatImageTimeout = 20 * time.Second
)

func dashChat(c *commonFlags, pf *pluginFlags, ag *agent.Agent, mc *modelControl, es *episodic.Store) dashboard.ChatControl {
	fb := feedbackControl{es: es, agentID: c.agent, session: ag.SessionID}
	imgs := &chatImages{store: ag.Attachments(), refuse: ownerReadGuard(c, pf)}
	cmds := cmdreg.ChatHost{Expand: ag.ExpandText, Whoami: whoami(c, mc), Ack: markOrNone(fb.Ack), Undo: markOrNone(fb.Undo), Image: imgs.attach}
	if ag.Compacts() {
		cmds.Compact = ag.CompactNow
	}
	return dashboard.ChatControl{Context: ag.ContextReport, Commands: cmds, Next: imgs.next, Held: imgs.waiting, Drop: imgs.drop}
}

func markOrNone(mark func() (string, error)) func() (string, error) {
	return func() (string, error) {
		said, err := mark()
		if errors.Is(err, episodic.ErrNotFound) {
			return "", dashboard.PlainError("there is no answer to mark yet")
		}
		return said, err
	}
}

type chatImages struct {
	store  *attach.Store
	refuse func(string) error
	mu     sync.Mutex
	held   []model.Image
}

func (p *chatImages) attach(ctx context.Context, arg string) (string, bool) {
	if p.store == nil {
		return "images can't be attached here", false
	}
	path := unquotedPath(arg)
	if path == "" {
		return "usage: /image <full path to an image file on the computer running Tenant>", false
	}
	not := func(why string) (string, bool) { return filepath.Base(path) + ": not attached: " + why, false }
	if !filepath.IsAbs(path) {
		return not("give the full path")
	}
	full := fmt.Sprintf("%d images are already waiting for your next message", maxChatImages)
	if p.waiting() >= maxChatImages {
		return not(full)
	}
	ctx, cancel := context.WithTimeout(ctx, chatImageTimeout)
	defer cancel()
	data, err := attach.ReadSource(path, func(path string) error { return p.guard(ctx, path) })
	if err != nil {
		return not(plainFileErr(err))
	}
	img, err := p.store.Add(ctx, data, filepath.Base(path))
	if err != nil {
		return not(plainFileErr(err))
	}
	if !p.hold(img) {
		return not(full)
	}
	return "attached " + img.Label(), true
}

func (p *chatImages) guard(ctx context.Context, path string) error {
	err := p.refuse(path)
	if err != nil {
		dashboard.ActionFailed.Log(ctx, "action", "chat image", "err", err)
	}
	return err
}

func (p *chatImages) waiting() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.held)
}

func (p *chatImages) hold(img model.Image) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.held) >= maxChatImages {
		return false
	}
	p.held = append(p.held, img)
	return true
}

func (p *chatImages) next(req agent.TurnRequest) agent.TurnRequest {
	p.mu.Lock()
	defer p.mu.Unlock()
	req.Images = append(req.Images, p.held...)
	p.held = nil
	return req
}

func (p *chatImages) drop() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.held = nil
}

func unquotedPath(arg string) string {
	path := strings.TrimSpace(arg)
	if n := len(path); n >= 2 && (path[0] == '"' || path[0] == '\'') && path[n-1] == path[0] {
		path = path[1 : n-1]
	}
	return path
}

func plainFileErr(err error) string {
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return "there is no such file"
	case errors.Is(err, fs.ErrPermission):
		return "Tenant may not read it"
	}
	return err.Error()
}

func launchModelName(c *commonFlags) string {
	if c.backend == "echo" || c.vllmModel == "" {
		return c.backend
	}
	return c.vllmModel
}

func whoami(c *commonFlags, mc *modelControl) func() (agentID, backend, model string) {
	return func() (string, string, string) {
		for _, p := range mc.ModelList() {
			if p.Active && p.Model != "" {
				return c.agent, c.backend, p.Model
			}
		}
		return c.agent, c.backend, launchModelName(c)
	}
}
