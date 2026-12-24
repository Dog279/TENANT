package dashboard

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"html/template"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"tenant/internal/agent"
	"tenant/internal/control"
)

type ConfirmView struct {
	Action, Label, Yes, Consequence string
	Hidden                          []HiddenField
	Danger, Inline                  bool
}

type HiddenField struct{ Name, Value string }

var uiFuncs = template.FuncMap{"mul5": func(n int) int { return n * 5 }, "confirm": confirmStep, "confirmGo": confirmGo, "inline": inlineStep, "visibleText": visibleText, "waited": waited}

func confirmStep(action, label, consequence string, kv ...string) (ConfirmView, error) {
	if len(kv)%2 != 0 {
		return ConfirmView{}, fmt.Errorf("confirm %s: odd number of hidden field arguments", action)
	}
	v := ConfirmView{Action: action, Label: label, Consequence: consequence, Yes: "Yes, " + lowerFirst(label), Danger: true}
	for i := 0; i < len(kv); i += 2 {
		v.Hidden = append(v.Hidden, HiddenField{Name: kv[i], Value: kv[i+1]})
	}
	return v, nil
}

func confirmGo(action, label, consequence string, kv ...string) (ConfirmView, error) {
	v, err := confirmStep(action, label, consequence, kv...)
	v.Danger = false
	return v, err
}

func inlineStep(v ConfirmView) ConfirmView {
	v.Inline = true
	return v
}

func lowerFirst(s string) string {
	r, n := utf8.DecodeRuneInString(s)
	return string(unicode.ToLower(r)) + s[n:]
}

func visibleText(s string) string { return control.VisibleText(s) }

func waited(secs int) string {
	switch {
	case secs < 60:
		return "waiting less than a minute"
	case secs < 3600:
		return "waiting " + strconv.Itoa(secs/60) + " min"
	}
	return "waiting " + strconv.Itoa(secs/3600) + " h"
}

const notConfirmed = "Nothing changed: that needs a second click to confirm."

func needConfirm(when func(*http.Request) bool, h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if (when == nil || when(r)) && r.FormValue("confirm") != "yes" {
			http.Error(w, notConfirmed, http.StatusPreconditionRequired)
			return
		}
		h(w, r)
	}
}

func confirmUnless(key string, safe ...string) func(*http.Request) bool {
	lower := make([]string, len(safe))
	for i, v := range safe {
		lower[i] = strings.ToLower(v)
	}
	return func(r *http.Request) bool {
		return !slices.Contains(lower, strings.ToLower(strings.TrimSpace(r.FormValue(key))))
	}
}

var flashKey = []byte(rand.Text())

func flashMAC(msg, errMsg string) string {
	m := hmac.New(sha256.New, flashKey)
	m.Write([]byte(url.Values{"msg": {msg}, "err": {errMsg}}.Encode()))
	return base64.RawURLEncoding.EncodeToString(m.Sum(nil))
}

func issuedFlash(q url.Values) (msg, errMsg string) {
	msg, errMsg = q.Get("msg"), q.Get("err")
	if !hmac.Equal([]byte(q.Get("flash")), []byte(flashMAC(msg, errMsg))) {
		return "", ""
	}
	return msg, errMsg
}

func dropFlash(q url.Values) {
	q.Del("msg")
	q.Del("err")
	q.Del("flash")
}

func redirectFlash(w http.ResponseWriter, r *http.Request, page, msg, errMsg string) {
	sep := "?"
	if strings.Contains(page, "?") {
		sep = "&"
	}
	switch {
	case errMsg != "":
		page += sep + "err=" + url.QueryEscape(errMsg) + "&flash=" + flashMAC("", errMsg)
	case msg != "":
		page += sep + "msg=" + url.QueryEscape(msg) + "&flash=" + flashMAC(msg, "")
	}
	http.Redirect(w, r, page, http.StatusSeeOther)
}

func (s *Server) formDone(w http.ResponseWriter, r *http.Request, page, msg, errMsg string, region func() (string, error)) {
	if errMsg != "" {
		region = nil
	}
	s.formReply(w, r, page, msg, errMsg, region)
}

func (s *Server) formWarn(w http.ResponseWriter, r *http.Request, page, warn string, region func() (string, error)) {
	s.formReply(w, r, page, "", warn, region)
}

func (s *Server) formReply(w http.ResponseWriter, r *http.Request, page, msg, errMsg string, region func() (string, error)) {
	if r.Header.Get("Datastar-Request") == "" {
		redirectFlash(w, r, page, msg, errMsg)
		return
	}
	toast, terr := s.uiPart("ui-toast", struct{ Msg, Err string }{msg, errMsg})
	status, serr := s.uiPart("ui-status", s.statusView())
	var body string
	var berr error
	if region != nil {
		body, berr = region()
	}
	if err := errors.Join(terr, serr, berr); err != nil {
		RenderFailed.Log(r.Context(), "page", page, "err", err)
	}
	setSSEHeaders(w)
	for _, p := range []struct{ mode, html string }{{"replace", toast}, {"", status}, {"", body}} {
		if p.html != "" {
			_, _ = w.Write(patchElements("", p.mode, p.html))
		}
	}
	flush(w)
}

func part(t *template.Template, name string, data any) (string, error) {
	var buf bytes.Buffer
	if err := t.ExecuteTemplate(&buf, name, data); err != nil {
		return "", err
	}
	return buf.String(), nil
}

type PlainError string

func (e PlainError) Error() string { return string(e) }

func (s *Server) flashFor(ctx context.Context, action string, err error, fallback string) string {
	var pe PlainError
	if errors.As(err, &pe) {
		return string(pe)
	}
	ActionFailed.Log(ctx, "action", action, "err", err)
	return fallback
}

type StatusView struct {
	Busy      *BusyView
	Approvals int
	Notices   []NoticeView
}

func (v StatusView) AlertCount() string {
	n := v.Approvals + len(v.Notices)
	switch {
	case n <= 0:
		return ""
	case n > 99:
		return "99+"
	}
	return strconv.Itoa(n)
}

type BusyView struct {
	Title, Since, Detail string
	Stop, StopLabel      string
	Answer               bool
}

type NoticeView struct{ Text, Href, Link string }

func (s *Server) statusView() StatusView {
	var v StatusView
	if s.approvals != nil {
		v.Approvals = len(s.approvals.Pending())
	}
	v.Busy = s.busyView(v.Approvals > 0)
	if s.safety != nil {
		var titles []string
		for _, p := range s.safety.Permissions() {
			if p.New {
				titles = append(titles, p.Title)
			}
		}
		if n := len(titles); n > 0 {
			v.Notices = append(v.Notices, NoticeView{
				Text: "An update added " + checks(n) + ": " + strings.Join(titles, ", ") + ". Your agent asks you first until you choose.",
				Href: "/safety", Link: "Review",
			})
		}
	}
	if s.access != nil {
		av := s.access.View()
		for _, ch := range []struct {
			name  string
			perms []PermissionRow
			inUse bool
		}{
			{"Discord", av.DiscordPerms, av.DiscordAvailable && av.RelayConfigured},
			{"Telegram", av.Telegram.Perms, av.Telegram.Available && av.Telegram.Configured},
			{"iMessage", av.IMessagePerms, av.IMessageAvailable && (av.ResponderOn || len(av.Handles) > 0)},
		} {
			if !ch.inUse {
				continue
			}
			n := 0
			for _, p := range ch.perms {
				if p.New {
					n++
				}
			}
			if n > 0 {
				verb := " ask"
				if n == 1 {
					verb = " asks"
				}
				v.Notices = append(v.Notices, NoticeView{
					Text: ch.name + " conversations: " + checks(n) + verb + " you first until you choose.",
					Href: "/access", Link: "Review",
				})
			}
		}
	}
	return v
}

func checks(n int) string {
	if n == 1 {
		return "1 new safety check"
	}
	return strconv.Itoa(n) + " new safety checks"
}

func (s *Server) busyView(approvals bool) *BusyView {
	mine, age := s.coord.busy()
	var gate bool
	var gateAge time.Duration
	if lr, ok := s.agent.(liveness); ok {
		gate, gateAge = lr.ActiveTurn()
	}
	var q agent.TurnQueueStatus
	if qr, ok := s.agent.(queueLiveness); ok {
		q = qr.TurnQueueStatus()
	}
	var queued *agent.TurnQueueEntry
	for i := range q.Entries {
		if q.Entries[i].Source == agent.RouteSurfaceDashboard {
			queued = &q.Entries[i]
			break
		}
	}
	switch {
	case s.coord.isOpening():
		return &BusyView{Title: "Your agent is opening a conversation", Since: shortDur(age), Stop: "/chat/stop", StopLabel: "Stop"}
	case mine && queued != nil:
		b := &BusyView{Title: "Your agent is busy with " + busyWith(q.ActiveSource), Since: shortDur(gateAge), Stop: "/chat/stop", StopLabel: "Cancel"}
		b.Detail = "Your message is #" + strconv.Itoa(queued.Position) + " in line, about " + shortDur(queued.ETA) + "."
		if queued.ETA <= 0 {
			b.Detail = "Your message is next. It starts when the current request finishes."
		}
		return b
	case mine:
		b := &BusyView{Title: "Your agent is answering a message", Since: shortDur(age), Detail: "New messages are added to this task.", Stop: "/chat/stop", StopLabel: "Stop"}
		if approvals {
			b.Detail, b.Answer = "It's paused until you answer a request.", true
		}
		return b
	case gate:
		return &BusyView{Title: "Your agent is busy with " + busyWith(q.ActiveSource), Since: shortDur(gateAge)}
	}
	return nil
}

func busyWith(source string) string {
	switch agent.RouteSurface(source) {
	case agent.RouteSurfaceRelay:
		return "a Discord or iMessage conversation"
	case agent.RouteSurfaceCron:
		return "a scheduled job or an alert"
	case agent.RouteSurfaceTUI:
		return "a message from the terminal"
	}
	return "another request"
}

func (s *Server) uiPart(name string, data any) (string, error) {
	var buf bytes.Buffer
	if err := s.tmpl.ui.ExecuteTemplate(&buf, name, data); err != nil {
		return "", err
	}
	return buf.String(), nil
}

func (s *Server) handleUIStatus(w http.ResponseWriter, r *http.Request) {
	part, err := s.uiPart("ui-status", s.statusView())
	if err != nil {
		RenderFailed.Log(r.Context(), "page", "ui-status", "err", err)
		w.WriteHeader(http.StatusNoContent)
		return
	}
	_ = writeDatastarPatch(w, part)
}

func (s *Server) served() http.Handler { return s.observe(s.secure(s.Handler())) }
