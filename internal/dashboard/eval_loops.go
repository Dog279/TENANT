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
		if l.Waiting {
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

func (s *Server) handleEvalLoopApplyForm(w http.ResponseWriter, r *http.Request) {
	c, ok := s.eval.(LoopControl)
	if !ok {
		s.evalDone(w, r, "", "")
		return
	}
	if err := c.ApplyLoop(strings.TrimSpace(r.FormValue("when"))); err != nil {
		s.formWarn(w, r, "/eval", s.flashFor(r.Context(), "loop apply", err, "Couldn't apply that change."), s.evalBody)
		return
	}
	s.evalDone(w, r, "Change applied.", "")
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
