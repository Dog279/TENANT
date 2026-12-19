package main

import (
	"context"
	"fmt"
	"sync"

	"tenant/internal/plugins/imessage"
	"tenant/internal/tui"
)

type imessageAllowManager struct {
	mu             sync.Mutex
	list           *imessage.AllowList
	persist        func(handles []string) error
	resp           *imessageResponderManager
	perms          tui.PermissionControl
	passive        bool
	persistPassive func(bool) error
	bridge         bool
}

func newIMessageAllowManager(initial []string, persist func([]string) error) *imessageAllowManager {
	return &imessageAllowManager{list: imessage.NewAllowList(initial), persist: persist}
}

func (m *imessageAllowManager) setResponder(r *imessageResponderManager) {
	m.mu.Lock()
	m.resp = r
	m.mu.Unlock()
}

func (m *imessageAllowManager) setPerms(p tui.PermissionControl) {
	m.mu.Lock()
	m.perms = p
	m.mu.Unlock()
}

func (m *imessageAllowManager) Perms() tui.PermissionControl {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.perms
}

func (m *imessageAllowManager) ResponderOn() bool {
	m.mu.Lock()
	r := m.resp
	m.mu.Unlock()
	return r != nil && r.On()
}

func (m *imessageAllowManager) SetResponder(on bool) (string, error) {
	m.mu.Lock()
	r := m.resp
	m.mu.Unlock()
	if r == nil {
		return "", fmt.Errorf("imessage responder unavailable here")
	}
	if !on {
		return r.Stop()
	}
	status, err := r.Start()
	if err != nil {
		return "", err
	}
	return status + " — " + m.modeNote(), nil
}

func (m *imessageAllowManager) loadConfig(cfgDir string, lc *launchConfig) {
	m.bridge = imessageBBURL(lc) != ""
	if lc == nil {
		return
	}
	m.passive = lc.IMessage.Passive
	m.persistPassive = func(on bool) error {
		return persistLaunchConfig(cfgDir, lc, func(lc *launchConfig) { lc.IMessage.Passive = on })
	}
}

func (m *imessageAllowManager) Passive() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.passive
}

func (m *imessageAllowManager) SetPassive(on bool) (string, error) {
	m.mu.Lock()
	m.passive = on
	persist := m.persistPassive
	m.mu.Unlock()
	if persist != nil {
		if err := persist(on); err != nil {
			return "", errNotSaved("imessage mode", err)
		}
	}
	if m.ResponderOn() {
		return "imessage responder " + m.modeNote(), nil
	}
	return m.SetResponder(true)
}

func (m *imessageAllowManager) modeNote() string {
	if m.Passive() {
		return "passive: reading every text, answering none (/imessage respond to answer)"
	}
	return "respond: answering allowed handles and the operator in 1:1 iMessage chats; everything else is only read"
}

func (m *imessageAllowManager) Drives(handle, operator string) bool {
	m.mu.Lock()
	l := m.list
	m.mu.Unlock()
	if l.Allows(handle) {
		return true
	}
	op := imessage.NormalizeHandle(operator)
	return op != "" && op == imessage.NormalizeHandle(handle)
}

func (m *imessageAllowManager) sendTo(ctx context.Context, chatGUID, text string) error {
	m.mu.Lock()
	r := m.resp
	m.mu.Unlock()
	if r == nil {
		return fmt.Errorf("imessage responder unavailable here")
	}
	return r.sendTo(ctx, chatGUID, text)
}

func (m *imessageAllowManager) AllowList() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.list.Handles()
}

func (m *imessageAllowManager) Allow(handle string) (string, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	next, norm, added := m.list.With(handle)
	if norm == "" {
		return "", false, fmt.Errorf("not a usable handle: %q (expected a phone number or email)", handle)
	}
	if !added {
		return norm, false, nil
	}
	if err := m.commitLocked(next); err != nil {
		return norm, false, err
	}
	return norm, true, nil
}

func (m *imessageAllowManager) Deny(handle string) (string, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	next, norm, removed := m.list.Without(handle)
	if !removed {
		return norm, false, nil
	}
	if err := m.commitLocked(next); err != nil {
		return norm, false, err
	}
	return norm, true, nil
}

func (m *imessageAllowManager) Clear() (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := m.list.Len()
	if n == 0 {
		return 0, nil
	}
	if err := m.commitLocked(imessage.NewAllowList(nil)); err != nil {
		return 0, err
	}
	return n, nil
}

func (m *imessageAllowManager) commitLocked(next *imessage.AllowList) error {
	if m.persist != nil {
		if err := m.persist(next.Handles()); err != nil {
			return err
		}
	}
	m.list = next
	return nil
}
