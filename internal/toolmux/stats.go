package toolmux

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"tenant/internal/fsperm"
)

const toolStatsSchemaVersion = 1

const (
	persistInterval = time.Minute
	staleAfter      = 10 * time.Minute
)

type toolStat struct {
	Calls         uint64 `json:"calls"`
	Errors        uint64 `json:"errors,omitempty"`
	ConfigErrors  uint64 `json:"config_errors,omitempty"`
	DisabledCalls uint64 `json:"disabled_calls,omitempty"`
	Canceled      uint64 `json:"canceled,omitempty"`
	LastCall      int64  `json:"last_call,omitempty"`
	LastOK        int64  `json:"last_ok,omitempty"`
	LastErr       int64  `json:"last_err,omitempty"`
	LastErrMsg    string `json:"last_err_msg,omitempty"`
}

func (a *toolStat) absorb(b *toolStat) {
	a.Calls += b.Calls
	a.Errors += b.Errors
	a.ConfigErrors += b.ConfigErrors
	a.DisabledCalls += b.DisabledCalls
	a.Canceled += b.Canceled
	if b.LastCall > a.LastCall {
		a.LastCall = b.LastCall
	}
	if b.LastOK > a.LastOK {
		a.LastOK = b.LastOK
	}
	if b.LastErr > a.LastErr {
		a.LastErr = b.LastErr
		if b.LastErrMsg != "" {
			a.LastErrMsg = b.LastErrMsg
		}
	}
}

type toolStatsFile struct {
	Schema  int                  `json:"schema"`
	Role    string               `json:"role"`
	Updated string               `json:"updated"`
	Tools   map[string]*toolStat `json:"tools"`
}

type Stats struct {
	mu    sync.Mutex
	tools map[string]*toolStat

	flushMu sync.Mutex
	failing bool

	role string
	path string
	now  func() time.Time
}

func NewStats(dataDir, role string) *Stats {
	s := &Stats{
		tools: map[string]*toolStat{},
		role:  role,
		path:  filepath.Join(dataDir, fmt.Sprintf("toolstats-%s-%d.json", role, os.Getpid())),
		now:   time.Now,
	}
	s.absorbAbandoned(dataDir)
	return s
}

func (s *Stats) absorbAbandoned(dataDir string) {
	matches, _ := filepath.Glob(filepath.Join(dataDir, "toolstats-"+s.role+"*.json"))
	for _, m := range matches {
		data, err := os.ReadFile(m)
		if err != nil {
			continue
		}
		var f toolStatsFile
		if json.Unmarshal(data, &f) != nil || f.Tools == nil {
			_ = os.Remove(m)
			continue
		}
		legacy := m == filepath.Join(dataDir, "toolstats-"+s.role+".json")
		if !legacy && m != s.path {
			if ts, terr := time.Parse(time.RFC3339, f.Updated); terr == nil && s.now().Sub(ts) < staleAfter {
				continue
			}
		}
		for name, st := range f.Tools {
			mine, ok := s.tools[name]
			if !ok {
				mine = &toolStat{}
				s.tools[name] = mine
			}
			mine.absorb(st)
		}
		_ = os.Remove(m)
	}
}

const (
	statOK       = "ok"
	statErr      = "error"
	statConfig   = "config_error"
	statDisabled = "disabled"
	statCanceled = "canceled"
)

func classifyDispatch(out string, isErr bool, err error) string {
	if err != nil {
		msg := err.Error()
		if strings.Contains(msg, "context canceled") || strings.Contains(msg, "context deadline exceeded") {
			return statCanceled
		}
	}
	if err == nil && !isErr {
		return statOK
	}
	if strings.Contains(out, "not configured") || strings.Contains(out, "is disabled (/enable") {
		return statConfig
	}
	return statErr
}

func (s *Stats) record(name, outcome string) {
	if s == nil {
		return
	}
	now := s.now().Unix()
	s.mu.Lock()
	defer s.mu.Unlock()
	st, ok := s.tools[name]
	if !ok {
		st = &toolStat{}
		s.tools[name] = st
	}
	if outcome == statDisabled {
		st.DisabledCalls++
		return
	}
	st.Calls++
	st.LastCall = now
	switch outcome {
	case statOK:
		st.LastOK = now
	case statCanceled:
		st.Canceled++
	case statConfig:
		st.ConfigErrors++
		st.LastErr = now
	default:
		st.Errors++
		st.LastErr = now
	}
}

func (s *Stats) noteError(name, msg string) {
	if s == nil {
		return
	}
	const cap = 160
	if len(msg) > cap {
		msg = msg[:cap]
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if st, ok := s.tools[name]; ok {
		st.LastErrMsg = msg
	}
}

func (s *Stats) flush() {
	if s == nil {
		return
	}
	s.mu.Lock()
	f := toolStatsFile{
		Schema:  toolStatsSchemaVersion,
		Role:    s.role,
		Updated: s.now().UTC().Format(time.RFC3339),
		Tools:   make(map[string]*toolStat, len(s.tools)),
	}
	for k, v := range s.tools {
		cp := *v
		f.Tools[k] = &cp
	}
	s.mu.Unlock()

	data, err := json.MarshalIndent(f, "", " ")
	if err != nil {
		return
	}
	s.flushMu.Lock()
	defer s.flushMu.Unlock()
	err = fsperm.ReplaceWithMode(s.path, data, 0o644)
	if err != nil && !s.failing {
		StatsNotSaved.Log(context.Background(), "path", s.path, "err", err)
	}
	s.failing = err != nil
}

func (s *Stats) StartPersist(every time.Duration) func() {
	if s == nil {
		return func() {}
	}
	done := make(chan struct{})
	go func() {
		t := time.NewTicker(every)
		defer t.Stop()
		for {
			select {
			case <-t.C:
				s.flush()
			case <-done:
				return
			}
		}
	}()
	var once sync.Once
	return func() {
		once.Do(func() {
			close(done)
			s.flush()
		})
	}
}
