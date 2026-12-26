package dashboard

import (
	"net/http"
	"strconv"
	"strings"
)

const (
	QualityGroup     = "quality"
	ImprovementGroup = "improvement"
)

type ImproveSettingsControl interface {
	ImproveSettings() ImproveSettingsView
	SetImproveSwitch(group string, on bool) error
	SetImproveLimits(atOnce int, timeLimit string, ask bool) error
}

type ImproveSettingsView struct {
	Quality     bool
	Improvement bool
	Live        bool
	AtOnce      int
	AtOnceMax   int
	TimeLimit   string
	Ask         bool
}

type ImproveSwitchView struct {
	Group string
	Name  string
	On    bool
	Live  bool
}

func (v ImproveSettingsView) Switch(group string) ImproveSwitchView {
	if group == QualityGroup {
		return ImproveSwitchView{Group: group, Name: "Quality", On: v.Quality, Live: v.Live}
	}
	return ImproveSwitchView{Group: group, Name: "Improvement", On: v.Improvement, Live: v.Live}
}

func (s *Server) whenOn(group string, h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if c, ok := s.eval.(ImproveSettingsControl); ok {
			if sw := c.ImproveSettings().Switch(group); !sw.On {
				s.evalDone(w, r, "", sw.Name+" is switched off.")
				return
			}
		}
		h(w, r)
	}
}

func (s *Server) handleEvalSwitchForm(w http.ResponseWriter, r *http.Request) {
	c, ok := s.eval.(ImproveSettingsControl)
	if !ok {
		s.evalDone(w, r, "", "")
		return
	}
	group := r.FormValue("group")
	on, err := strconv.ParseBool(r.FormValue("on"))
	if err != nil || group != QualityGroup && group != ImprovementGroup {
		s.evalDone(w, r, "", "Pick Quality or Improvement, on or off.")
		return
	}
	if err := c.SetImproveSwitch(group, on); err != nil {
		s.evalDone(w, r, "", s.flashFor(r.Context(), "improve switch", err, "Couldn't save that."))
		return
	}
	state := " is off."
	if on {
		state = " is on."
	}
	s.evalDone(w, r, ImproveSettingsView{}.Switch(group).Name+state, "")
}

func (s *Server) handleEvalLimitsForm(w http.ResponseWriter, r *http.Request) {
	c, ok := s.eval.(ImproveSettingsControl)
	if !ok {
		s.evalDone(w, r, "", "")
		return
	}
	atOnce, err := strconv.Atoi(strings.TrimSpace(r.FormValue("at_once")))
	approval := r.FormValue("approval")
	if err != nil || approval != "ask" && approval != "allow" {
		s.evalDone(w, r, "", "Give a number for at once, and Apply or Ask first for kept changes.")
		return
	}
	if err := c.SetImproveLimits(atOnce, r.FormValue("time_limit"), approval == "ask"); err != nil {
		s.evalDone(w, r, "", s.flashFor(r.Context(), "improve limits", err, "Couldn't save that."))
		return
	}
	s.evalDone(w, r, "Saved.", "")
}
