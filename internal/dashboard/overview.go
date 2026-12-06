package dashboard

// overview.go is the Overview page: what needs the operator, how the agent
// is, and what it did over a day, a week or a month. The figures (tokens,
// turns, time) are read from the run records (runs.db), one row a turn; the
// cost is an estimate, those tokens at the rates config.json's budgets name,
// and is left out while no rate is set. The newest of what happened is those
// turns again, with the alerts, the approvals a person answered and the
// fleet's links from the log book, each in this page's own words. What was
// said in a turn is not shown: the log book keeps it masked, and this page
// reveals nothing. On the page a turn is a "task" (DESIGN.md, Voice).
//
// The chart is drawn here, as bars with sizes worked out on the server: no
// script and no chart library.

import (
	"context"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"tenant/internal/logs/event"
	"tenant/internal/logs/query"
	"tenant/internal/logs/store"
)

// UsageRun is one run record as the Overview reads it: a turn, or a
// sub-agent's run inside one (ParentTraceID), without what was said or
// called in it. cmd/tenant fills it from runs.db.
type UsageRun struct {
	TraceID, ParentTraceID, AgentID string
	Source                          string // where the turn came from: tui, dashboard, relay, cron, peer, research, headless
	StartedAt                       time.Time
	LatencyMS                       int64
	PromptTokens, CompletionTokens  int
	ToolCalls                       int    // how many
	Outcome, ErrorClass             string // running, success, partial or error
}

// SetUsage gives the Overview its figures: runs lists the run records from a
// time on, oldest first, and rates is what a million input and output tokens
// cost, in dollars, as config.json has it now (0, 0: no estimate).
func (s *Server) SetUsage(runs func(ctx context.Context, since time.Time) ([]UsageRun, error), rates func() (in, out float64)) {
	s.usageRuns, s.usageRates = runs, rates
}

// The chart: its bars' room in px, and the box it stands in.
const (
	ovPlot   = 176
	ovHeight = 200
	ovFeedN  = 8 // rows of "what happened"
)

type overviewData struct {
	layoutData
	Days   int // the range: 1 (today), 7 or 30
	Ranges []ovRange
	Needs  []ovNeed

	// The agent's state: alerts in the last day and the newest one's message,
	// a model call that failed in the last hour, the model in use.
	Alerts       int
	AlertLatest  string
	ModelTrouble string // how long ago a model call last failed, within the hour
	ActiveModel  string
	ModelOffline bool

	HasUsage bool   // run records are wired
	LoadErr  string // they could not be read
	HasRates bool
	Tokens   ovTile
	Cost     ovTile
	Turns    ovTile
	Chart    ovChart
	In, Out  int // the range's tokens, for the in and out bar
	InText   string
	OutText  string
	FeedHead string
	Feed     []ovEvent

	Fleet    *ovFleet
	ActTools int // the tools that change things that are on (actTools)

	HasQuality      bool
	QualityScore    float64
	QualityUnscored bool
	QualityTrend    string // "up" | "steady" | "down"
}

type ovRange struct {
	Key, Label string
	On         bool
}

// ovNeed is one line of "Needs you": Tone is warn, err or "" (a notice).
type ovNeed struct{ Tone, Text, Href, Link string }

type ovTile struct {
	Label, Value, Sub string
	Spark             []ovSpark // the last 7 days, today last
}

type ovSpark struct {
	H     int // px
	Today bool
}

type ovChart struct {
	Title, Note string
	Empty       bool
	Cols        []ovCol
	Ticks       []ovTick
}

// ovCol is one bar: an hour or a day.
type ovCol struct {
	Tip     string // what a pointer on it reads
	In, Out int    // px
	Label   string // the tallest bar's figure
	Side    string // l or r: where that figure hangs when the bar is at an edge
	X       string // under the bar; "" on the ones in between
	Future  bool
	// The same figures as text, for the table under the chart.
	Name, Turns, InText, OutText, Cost string
}

type ovTick struct {
	Top   int // px from the top of the box
	Label string
}

type ovEvent struct {
	at                    time.Time
	When, Tag, Tone, Text string
	Meta, Href            string
}

type ovFleet struct {
	Dots   []bool // a machine each, online first
	Online int
	Off    string // the ones that are not, by name
}

// ovUsage is the run records summed for the page.
type ovUsage struct {
	Buckets       []ovBucket // 24 hours of today, or the range's days, today last
	Week          []ovBucket // the last 7 days
	In, Out       int        // tokens in the range
	Turns, Failed int        // a sub-agent's run is its turn's work, not a turn
	AvgMS         int64      // a finished turn's time, on average
}

type ovBucket struct {
	Start          time.Time
	In, Out, Turns int
	Future         bool
}

func dayStart(t time.Time) time.Time {
	y, m, d := t.Date()
	return time.Date(y, m, d, 0, 0, 0, 0, t.Location())
}

// ovSince is how far back the page reads for a range: the range, and never
// less than the week the tiles' small bars show.
func ovSince(days int, now time.Time) time.Time {
	return dayStart(now).AddDate(0, 0, 1-max(days, 7))
}

// ovSummarize sums runs for a range of days ending now. A day is the
// operator's: now carries the time zone.
func ovSummarize(runs []UsageRun, days int, now time.Time) ovUsage {
	today := dayStart(now)
	daily := func(n int) []ovBucket {
		b := make([]ovBucket, n)
		for i := range b {
			b[i].Start = today.AddDate(0, 0, i-(n-1))
		}
		return b
	}
	u := ovUsage{Week: daily(7)}
	if days == 1 {
		u.Buckets = make([]ovBucket, 24)
		y, m, d := now.Date()
		for h := range u.Buckets {
			u.Buckets[h] = ovBucket{Start: time.Date(y, m, d, h, 0, 0, 0, now.Location()), Future: h > now.Hour()}
		}
	} else {
		u.Buckets = daily(days)
	}
	from := u.Buckets[0].Start
	var done, doneMS int64
	for _, r := range runs {
		at := r.StartedAt.In(now.Location())
		if at.After(now) {
			continue
		}
		add := func(b []ovBucket, i int) {
			if i < 0 || i >= len(b) {
				return
			}
			b[i].In += r.PromptTokens
			b[i].Out += r.CompletionTokens
			if r.ParentTraceID == "" {
				b[i].Turns++
			}
		}
		// Rounded, so a day of 23 or 25 hours is still one day back.
		back := int(math.Round(today.Sub(dayStart(at)).Hours() / 24))
		add(u.Week, 6-back)
		if at.Before(from) {
			continue
		}
		if days == 1 {
			add(u.Buckets, at.Hour())
		} else {
			add(u.Buckets, days-1-back)
		}
		u.In += r.PromptTokens
		u.Out += r.CompletionTokens
		if r.ParentTraceID != "" {
			continue
		}
		u.Turns++
		if r.Outcome == "running" {
			continue
		}
		if r.Outcome == "error" {
			u.Failed++
		}
		done++
		doneMS += r.LatencyMS
	}
	if done > 0 {
		u.AvgMS = doneMS / done
	}
	return u
}

func ovCost(in, out int, rateIn, rateOut float64) float64 {
	return float64(in)*rateIn/1e6 + float64(out)*rateOut/1e6
}

func ovDollars(v float64) string { return fmt.Sprintf("$%.2f", v) }

// ovTokens writes a token count short: 812, 8.4K, 612K, 4.08M.
func ovTokens(n int) string {
	trim := func(s string) string { return strings.TrimSuffix(strings.TrimRight(s, "0"), ".") }
	switch {
	case n >= 999_500:
		return trim(fmt.Sprintf("%.2f", float64(n)/1e6)) + "M"
	case n >= 10_000:
		return strconv.Itoa(int(math.Round(float64(n)/1000))) + "K"
	case n >= 1_000:
		return trim(fmt.Sprintf("%.1f", float64(n)/1000)) + "K"
	}
	return strconv.Itoa(n)
}

// ovCount writes a count with its thousands apart: 1,180.
func ovCount(n int) string {
	s := strconv.Itoa(n)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return s
}

func ovDur(ms int64) string {
	d := time.Duration(ms) * time.Millisecond
	switch {
	case d < time.Second:
		return "under a second"
	case d < time.Minute:
		return fmt.Sprintf("%d s", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%d min %d s", int(d.Minutes()), int(d.Seconds())%60)
	}
	return fmt.Sprintf("%d h %d min", int(d.Hours()), int(d.Minutes())%60)
}

// ovScale is the top of the chart's scale for a tallest bar of v: the next
// of 1, 2, 4 and 8 times a power of ten, so its quarters are round numbers.
func ovScale(v int) int {
	if v <= 4 {
		return 4
	}
	p := math.Pow(10, math.Floor(math.Log10(float64(v))))
	for _, m := range []float64{1, 2, 4, 8} {
		if m*p >= float64(v) {
			return int(m * p)
		}
	}
	return int(10 * p)
}

// ovBars is values as small bars of at most h px, the last one today's.
func ovBars(vals []float64, h int) []ovSpark {
	top := slices.Max(vals)
	out := make([]ovSpark, len(vals))
	for i, v := range vals {
		px := 2 // a day with nothing still has its place
		if top > 0 && v > 0 {
			px = max(3, int(math.Round(v/top*float64(h))))
		}
		out[i] = ovSpark{H: px, Today: i == len(vals)-1}
	}
	return out
}

// ovChartOf draws the range's buckets: a bar an hour or a day, input under
// output, with the tallest one's figure on it and each one's in its tip.
func ovChartOf(u ovUsage, days int, rateIn, rateOut float64) ovChart {
	c := ovChart{Title: "Today, hour by hour"}
	if days > 1 {
		c.Title = fmt.Sprintf("Tokens by day, last %d days", days)
	}
	peak, tallest := -1, 0
	for i, b := range u.Buckets {
		if t := b.In + b.Out; t > tallest {
			peak, tallest = i, t
		}
	}
	if peak < 0 {
		c.Empty = true
		return c
	}
	priced := rateIn > 0 || rateOut > 0
	top := ovScale(tallest)
	px := func(v int) int {
		if v <= 0 {
			return 0
		}
		return max(2, int(math.Round(float64(v)/float64(top)*ovPlot)))
	}
	for q := 0; q <= 4; q++ {
		c.Ticks = append(c.Ticks, ovTick{Top: ovHeight - q*ovPlot/4, Label: ovTokens(top / 4 * q)})
	}
	n := len(u.Buckets)
	for i, b := range u.Buckets {
		name, x := b.Start.Format("Jan 2"), ""
		switch {
		case days == 1:
			name = b.Start.Format("15:04")
			if i%3 == 0 {
				x = b.Start.Format("15")
			}
		case days <= 7 || (n-1-i)%5 == 0:
			x = name
		}
		col := ovCol{X: x, Future: b.Future, In: px(b.In), Out: px(b.Out),
			Name: name, Turns: strconv.Itoa(b.Turns), InText: ovTokens(b.In), OutText: ovTokens(b.Out)}
		if priced {
			col.Cost = ovDollars(ovCost(b.In, b.Out, rateIn, rateOut))
		}
		switch {
		case b.Future:
			col.Tip = name + ": not yet"
		default:
			col.Tip = fmt.Sprintf("%s: %s, %s in, %s out", name, plural(b.Turns, "task"), ovTokens(b.In), ovTokens(b.Out))
			if priced {
				col.Tip += ", about " + col.Cost
			}
		}
		if i == peak {
			col.Label = ovTokens(b.In + b.Out)
			if priced {
				col.Label += " · " + col.Cost
			}
			if i < 2 {
				col.Side = "l"
			} else if i > n-3 {
				col.Side = "r"
			}
		}
		c.Cols = append(c.Cols, col)
	}
	when := u.Buckets[peak].Start.Format("Jan 2")
	if days == 1 {
		when = "at " + u.Buckets[peak].Start.Format("15:04")
	} else {
		when = "on " + when
	}
	c.Note = "Most tokens " + when + "."
	return c
}

// ovSources is where a turn came from, in the page's words.
var ovSources = map[string]string{
	"tui": "Terminal chat", "dashboard": "Dashboard chat", "relay": "Message", "cron": "Scheduled job",
	"peer": "Peer", "research": "Research", "headless": "Command line",
}

// ovRunEvent is a run as a line of "what happened": where it came from, how
// it ended, and what it used. Never what was said in it.
func ovRunEvent(r UsageRun, loc *time.Location, rateIn, rateOut float64) ovEvent {
	e := ovEvent{at: r.StartedAt, Tag: ovSources[r.Source], Href: "/logs?q=" + url.QueryEscape("trace:"+r.TraceID)}
	if e.Tag == "" {
		e.Tag = "Task"
	}
	took := ovDur(r.LatencyMS)
	switch r.Outcome {
	case "running":
		e.Text = "Running since " + r.StartedAt.In(loc).Format("15:04")
	case "error":
		e.Tone, e.Text = "err", "Failed after "+took
		if r.ErrorClass != "" {
			e.Text += ": " + r.ErrorClass
		}
	case "partial":
		e.Text = "Stopped early after " + took
	default:
		e.Text = "Finished in " + took
	}
	if r.ParentTraceID != "" {
		e.Tag = "Sub-agent"
		if r.AgentID != "" {
			e.Text = r.AgentID + ": " + strings.ToLower(e.Text[:1]) + e.Text[1:]
		}
	}
	var meta []string
	if r.ToolCalls > 0 {
		meta = append(meta, plural(r.ToolCalls, "tool call"))
	}
	if t := r.PromptTokens + r.CompletionTokens; t > 0 {
		meta = append(meta, ovTokens(t)+" tokens")
		if rateIn > 0 || rateOut > 0 {
			meta = append(meta, ovDollars(ovCost(r.PromptTokens, r.CompletionTokens, rateIn, rateOut)))
		}
	}
	e.Meta = strings.Join(meta, " · ")
	return e
}

// ovLogKinds are the log book's events that belong beside the turns: an
// alert that fired, an approval a person gave or refused (not one a standing
// setting allowed: those are every call), a fleet machine's link made or
// lost. Each is said in the page's words from the event's own fields, never
// as the record's message, which is written for the log book.
var ovLogKinds = []struct{ filter, tag string }{
	{"provider:alerts id:1001", "Alert"},
	{"provider:security id:4102-4103 data.via:operator", "Approval"},
	{"provider:fleet id:1101-1102", "Fleet"},
}

// ovField is an event's field as text; a masked one stays masked.
func ovField(e event.Event, key string) string {
	for _, f := range e.Data {
		if f.Key == key {
			return f.Text()
		}
	}
	return ""
}

// ovLogEvent is one of ovLogKinds as a line of "what happened". areas names
// the safety areas by their id.
func ovLogEvent(e event.Event, tag string, areas map[string]string) ovEvent {
	ev := ovEvent{at: e.Time, Tag: tag, Href: "/logs/event/" + strconv.FormatUint(e.Seq, 10)}
	switch tag {
	case "Alert":
		ev.Tone, ev.Text = "err", "An alert fired"
		if rule := ovField(e, "rule"); rule != "" {
			ev.Text += ": " + rule
		}
	case "Approval":
		area := areas[ovField(e, "category")]
		if area == "" {
			area = "an action"
		}
		if e.ID == 4103 {
			ev.Tone, ev.Text = "warn", "Refused: "+area
			break
		}
		how := map[string]string{"once": "once", "session": "for the rest of this session", "always": "from now on"}[ovField(e, "grant")]
		ev.Text = strings.TrimSpace("Allowed "+how) + ": " + area
	default:
		name := ovField(e, "name")
		if name == "" {
			name = "A machine"
		}
		ev.Text = name + " connected"
		if e.ID == 1102 {
			ev.Tone, ev.Text = "warn", name+" disconnected"
		}
	}
	return ev
}

// ovFeed is the newest of what happened since from: the turns, and the log
// book's events of ovLogKinds, newest first.
func (s *Server) ovFeed(ctx context.Context, runs []UsageRun, from, now time.Time, days int, rateIn, rateOut float64) []ovEvent {
	var evs []ovEvent
	for i := len(runs) - 1; i >= 0 && len(evs) < ovFeedN; i-- {
		if r := runs[i]; !r.StartedAt.Before(from) && !r.StartedAt.After(now) {
			evs = append(evs, ovRunEvent(r, now.Location(), rateIn, rateOut))
		}
	}
	if _, st := s.logbookStore(); st != nil {
		areas := map[string]string{}
		if s.safety != nil {
			for _, p := range s.safety.Permissions() {
				areas[p.Category] = p.Title
			}
		}
		for _, k := range ovLogKinds {
			f, err := query.Parse(k.filter + " since:" + from.UTC().Format(time.RFC3339))
			if err != nil {
				continue
			}
			found, _, _, err := st.Query(ctx, f, store.Cursor{}, ovFeedN, true)
			if err != nil {
				continue // the page still has its turns
			}
			for _, e := range found {
				evs = append(evs, ovLogEvent(e, k.tag, areas))
			}
		}
	}
	slices.SortStableFunc(evs, func(a, b ovEvent) int { return b.at.Compare(a.at) })
	if len(evs) > ovFeedN {
		evs = evs[:ovFeedN]
	}
	layout := "15:04"
	if days > 1 {
		layout = "Jan 2 15:04"
	}
	for i := range evs {
		evs[i].When = evs[i].at.In(now.Location()).Format(layout)
	}
	return evs
}

// ovNeeds is what waits for the operator, the most pressing first.
func (s *Server) ovNeeds(d *overviewData, skillsWaiting int) []ovNeed {
	var out []ovNeed
	st := s.statusView()
	if n := st.Approvals; n > 0 {
		text := plural(n, "action") + " are waiting for your OK"
		if n == 1 {
			text = "1 action is waiting for your OK"
		}
		out = append(out, ovNeed{"warn", text, "/safety", "Answer"})
	}
	if d.ModelTrouble != "" {
		out = append(out, ovNeed{"err", "Your agent can't reach its model (failed " + d.ModelTrouble + ")", "/logs?q=log:model", "Open the log"})
	}
	if d.Alerts > 0 {
		out = append(out, ovNeed{"err", plural(d.Alerts, "alert") + " in the last day", "/logs?q=log:alerts", "Open"})
	}
	if s.mcp != nil {
		for _, v := range s.mcp.Servers() {
			if v.NeedsReauth {
				out = append(out, ovNeed{"err", strings.TrimPrefix(v.Label, "mcp:") + " needs a new sign-in", "/mcp", "Reconnect"})
			}
		}
	}
	for _, n := range st.Notices {
		out = append(out, ovNeed{"", n.Text, n.Href, n.Link})
	}
	if skillsWaiting > 0 {
		text := plural(skillsWaiting, "new skill") + " are waiting for your OK"
		if skillsWaiting == 1 {
			text = "1 new skill is waiting for your OK"
		}
		out = append(out, ovNeed{"", text, "/skills", "Review"})
	}
	return out
}

// ovFleetOf is the fleet's machines as dots, for a master that holds the
// fleet itself (only it knows which are online); nil otherwise.
func (s *Server) ovFleetOf() *ovFleet {
	if s.fleet == nil {
		return nil
	}
	v := s.fleet.View()
	if !v.Master || !v.Here {
		return nil
	}
	f := &ovFleet{}
	var off []string
	for _, m := range v.Machines {
		if m.State != "confirmed" {
			continue
		}
		if m.Online {
			f.Online++
		} else {
			off = append(off, m.Name)
		}
	}
	total := f.Online + len(off)
	if total == 0 {
		return nil
	}
	f.Dots = make([]bool, total)
	for i := range f.Online {
		f.Dots[i] = true
	}
	if more := len(off) - 3; more > 0 {
		off = append(off[:3], fmt.Sprintf("%d more", more))
	}
	f.Off = strings.Join(off, ", ")
	return f
}

// ovDays reads ?range=: 1d (the default), 7d or 30d.
func ovDays(r *http.Request) int {
	switch r.URL.Query().Get("range") {
	case "7d":
		return 7
	case "30d":
		return 30
	}
	return 1
}

func (s *Server) handleDashboardPage(w http.ResponseWriter, r *http.Request) {
	ctx, now, days := r.Context(), time.Now(), ovDays(r)
	if s.usageNow != nil {
		now = s.usageNow()
	}
	d := overviewData{layoutData: layoutData{Title: "Overview", Page: "dashboard"}, Days: days}
	for _, o := range []struct {
		n     int
		label string
	}{{1, "1 day"}, {7, "7 days"}, {30, "30 days"}} {
		d.Ranges = append(d.Ranges, ovRange{Key: strconv.Itoa(o.n) + "d", Label: o.label, On: o.n == days})
	}
	skillsWaiting := 0
	if s.skills != nil {
		for _, sk := range s.skills.Skills() {
			if sk.Status == "proposed" {
				skillsWaiting++
			}
		}
	}
	if s.eval != nil {
		if sch := s.eval.Schedule(); sch.HasRun {
			d.HasQuality, d.QualityScore, d.QualityUnscored, d.QualityTrend = true, sch.LastScore, sch.Unscored, sch.Trend
		}
	}
	if s.models != nil {
		for _, m := range s.models.Models() {
			if m.Active {
				d.ActiveModel, d.ModelOffline = m.Name, m.Degraded
				if m.Model != "" {
					d.ActiveModel = m.Name + " · " + m.Model
				}
				break
			}
		}
	}
	d.Alerts, d.AlertLatest = s.recentAlerts(ctx)
	if at := s.modelTrouble(ctx); !at.IsZero() {
		d.ModelTrouble = relAge(at)
	}
	d.Needs = s.ovNeeds(&d, skillsWaiting)
	d.Fleet = s.ovFleetOf()
	d.ActTools = actTools(s.toolList())
	if s.usageRuns != nil {
		d.HasUsage = true
		s.ovFigures(ctx, &d, now)
	}
	s.render(w, s.tmpl.dashboard, d)
}

// ovFigures fills the page's figures from the run records: the tiles, the
// chart, the in and out bar and what happened.
func (s *Server) ovFigures(ctx context.Context, d *overviewData, now time.Time) {
	runs, err := s.usageRuns(ctx, ovSince(d.Days, now))
	if err != nil {
		d.LoadErr = s.flashFor(ctx, "overview figures", err, "Couldn't read the run records. Reload the page to try again.")
		return
	}
	var rateIn, rateOut float64
	if s.usageRates != nil {
		rateIn, rateOut = s.usageRates()
	}
	d.HasRates = rateIn > 0 || rateOut > 0
	u := ovSummarize(runs, d.Days, now)
	span := "today"
	if d.Days > 1 {
		span = fmt.Sprintf("in the last %d days", d.Days)
	}
	week, today := u.Week, u.Week[len(u.Week)-1]
	var wIn, wOut int
	tok, cost, turns := make([]float64, len(week)), make([]float64, len(week)), make([]float64, len(week))
	for i, b := range week {
		wIn, wOut = wIn+b.In, wOut+b.Out
		tok[i], cost[i], turns[i] = float64(b.In+b.Out), ovCost(b.In, b.Out, rateIn, rateOut), float64(b.Turns)
	}
	// Beside the range's figure, the other one: the week's for a day, the
	// day's for a week or a month.
	other := func(day, week string) string {
		if d.Days == 1 {
			return week + " in the last 7 days."
		}
		return day + " today."
	}
	d.Tokens = ovTile{Label: "Tokens " + span, Value: ovTokens(u.In + u.Out), Sub: other(ovTokens(today.In+today.Out), ovTokens(wIn+wOut)), Spark: ovBars(tok, 30)}
	d.Cost = ovTile{Label: "Estimated cost " + span}
	if d.HasRates {
		d.Cost.Value = ovDollars(ovCost(u.In, u.Out, rateIn, rateOut))
		d.Cost.Sub = other(ovDollars(ovCost(today.In, today.Out, rateIn, rateOut)), ovDollars(ovCost(wIn, wOut, rateIn, rateOut)))
		d.Cost.Spark = ovBars(cost, 30)
	}
	d.Turns = ovTile{Label: "Tasks " + span, Value: ovCount(u.Turns), Spark: ovBars(turns, 30)}
	switch {
	case u.Turns == 0:
		d.Turns.Sub = "None yet."
	case u.Failed == 0:
		d.Turns.Sub = "None failed."
	default:
		d.Turns.Sub = ovCount(u.Failed) + " failed."
	}
	if u.AvgMS > 0 {
		d.Turns.Sub += " " + ovDur(u.AvgMS) + " a task on average."
	}
	d.Chart = ovChartOf(u, d.Days, rateIn, rateOut)
	d.In, d.Out, d.InText, d.OutText = u.In, u.Out, ovTokens(u.In), ovTokens(u.Out)
	d.FeedHead = "What happened today"
	if d.Days > 1 {
		d.FeedHead = fmt.Sprintf("Latest in the last %d days", d.Days)
	}
	d.Feed = s.ovFeed(ctx, runs, u.Buckets[0].Start, now, d.Days, rateIn, rateOut)
}
