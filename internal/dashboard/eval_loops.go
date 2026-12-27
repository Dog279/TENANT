package dashboard

import (
	"net/http"
	"strings"
)

type LoopControl interface {
	Loops() *LoopsView
	RunLoop() (string, error)
	ApplyLoop(when string) error
	DismissLoop(when string) error
	RevertLoop(when string) error
	KeepLoop(when string) error
	WidenLoop(when string) error
}

type LoopsView struct {
	Loops    []LoopView
	Running  bool
	NoChecks bool
	Failed   string
}

func (v LoopsView) Waiting() int {
	n := 0
	for _, l := range v.Loops {
		if l.Waiting || l.Revert {
			n++
		}
	}
	return n
}

type LoopView struct {
	ID           string
	When         string
	Checks       string
	Job          string
	State        string
	Gains        string
	Waiting      bool
	Revert       bool
	Widen        bool
	Failed       string
	Why          string
	Skills       []LoopSkillView
	Instructions []string
	Notes        []LoopNoteView
	Pairs        []LoopPairView
	Runs         []string
}

type LoopSkillView struct {
	Name        string
	Description string
	Recipe      string
}

type LoopNoteView struct {
	Check string
	Text  string
}

type LoopPairView struct {
	Check   string
	Run     int
	Result  string
	Reasons []string
}

type loopStep struct{ Path, Label string }

func (l LoopView) Steps() []loopStep {
	switch {
	case l.Revert:
		return []loopStep{{"/eval/loop/revert", "Revert"}, {"/eval/loop/keep", "Keep"}}
	case l.Widen:
		return []loopStep{{"/eval/loop/widen", "Apply to the agent"}}
	}
	return nil
}

func (l LoopView) Changed() string {
	var names, parts []string
	for _, sk := range l.Skills {
		names = append(names, sk.Name)
	}
	if len(names) > 0 {
		parts = append(parts, strings.Join(names, ", "))
	}
	if len(l.Instructions) > 0 {
		parts = append(parts, "instructions")
	}
	return strings.Join(parts, " + ")
}

func (s *Server) handleEvalLoopRunForm(w http.ResponseWriter, r *http.Request) {
	c, ok := s.eval.(LoopControl)
	if !ok {
		s.evalDone(w, r, "", "")
		return
	}
	msg, err := c.RunLoop()
	if err != nil {
		s.evalDone(w, r, "", s.flashFor(r.Context(), "loop run", err, "Couldn't start a loop."))
		return
	}
	s.evalDone(w, r, msg, "")
}

func (s *Server) handleEvalLoopDecide(name, done, failed string, act func(LoopControl, string) error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		c, ok := s.eval.(LoopControl)
		if !ok {
			s.evalDone(w, r, "", "")
			return
		}
		if err := act(c, strings.TrimSpace(r.FormValue("when"))); err != nil {
			s.formWarn(w, r, "/eval", s.flashFor(r.Context(), name, err, failed), s.evalBody)
			return
		}
		s.evalDone(w, r, done, "")
	}
}

func (s *Server) handleEvalLoopDismissForm(w http.ResponseWriter, r *http.Request) {
	c, ok := s.eval.(LoopControl)
	if !ok {
		s.evalDone(w, r, "", "")
		return
	}
	if err := c.DismissLoop(strings.TrimSpace(r.FormValue("when"))); err != nil {
		s.evalDone(w, r, "", s.flashFor(r.Context(), "loop dismiss", err, "Couldn't dismiss that change."))
		return
	}
	s.evalDone(w, r, "Change dismissed.", "")
}
