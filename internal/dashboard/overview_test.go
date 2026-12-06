package dashboard

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"testing"
	"time"

	"tenant/internal/control"
	"tenant/internal/logs/event"
	"tenant/internal/runtrace"
)

func noRuns(context.Context, time.Time) ([]runtrace.Brief, error) { return nil, nil }

// ovZone is a zone that is not UTC and not the test machine's: a day is the
// operator's, whatever the records' own time zone.
var ovZone = time.FixedZone("test", -8*3600)

// ovNow is 15:30 on a Saturday.
var ovNow = time.Date(2026, 12, 5, 15, 30, 0, 0, ovZone)

func ovAt(day, hour, min int) time.Time {
	return time.Date(2026, 12, day, hour, min, 0, 0, ovZone).UTC()
}

// ovRuns is a week of runs: three turns and a sub-agent's run today (one
// still running, one failed), one turn yesterday, one six days back, one
// eight days back, and one after "now", which a clock that jumped could leave.
func ovRuns() []runtrace.Brief {
	return []runtrace.Brief{
		{TraceID: "t-old", Source: "tui", StartedAt: time.Date(2026, 11, 27, 9, 0, 0, 0, ovZone), PromptTokens: 9000, CompletionTokens: 900, Outcome: "success", LatencyMS: 1000},
		{TraceID: "t-wk", Source: "cron", StartedAt: time.Date(2026, 11, 29, 7, 0, 0, 0, ovZone), PromptTokens: 40000, CompletionTokens: 4000, Outcome: "success", LatencyMS: 100000},
		{TraceID: "t-yd", Source: "relay", StartedAt: ovAt(4, 23, 59), PromptTokens: 8000, CompletionTokens: 0, Outcome: "partial", LatencyMS: 4000},
		{TraceID: "t-a", Source: "dashboard", StartedAt: ovAt(5, 0, 0), PromptTokens: 100000, CompletionTokens: 10000, ToolCalls: 14, Outcome: "success", LatencyMS: 22000},
		{TraceID: "t-sub", ParentTraceID: "t-a", AgentID: "Researcher", Source: "dashboard", StartedAt: ovAt(5, 0, 5), PromptTokens: 50000, CompletionTokens: 5000, ToolCalls: 1, Outcome: "success", LatencyMS: 9000},
		{TraceID: "t-b", Source: "cron", StartedAt: ovAt(5, 13, 10), PromptTokens: 148000, CompletionTokens: 20000, Outcome: "error", ErrorClass: "timeout", LatencyMS: 100000},
		{TraceID: "t-c", Source: "tui", StartedAt: ovAt(5, 15, 2), PromptTokens: 2000, CompletionTokens: 0, Outcome: "running"},
		{TraceID: "t-next", Source: "tui", StartedAt: ovAt(5, 16, 0), PromptTokens: 7, CompletionTokens: 7, Outcome: "success"},
	}
}

// A day's figures are today's, by the hour; a week's and a month's by the
// day. A sub-agent's run adds its tokens and is no turn of its own; a run
// still under way is a turn with no time yet; the hours to come are marked.
func TestOvSummarize(t *testing.T) {
	u := ovSummarize(ovRuns(), 1, ovNow)
	if len(u.Buckets) != 24 || u.In != 300000 || u.Out != 35000 || u.Turns != 3 || u.Failed != 1 || u.AvgMS != 61000 {
		t.Errorf("today: %d buckets, %d in, %d out, %d turns, %d failed, %d ms a turn; want 24, 300000, 35000, 3, 1, 61000", len(u.Buckets), u.In, u.Out, u.Turns, u.Failed, u.AvgMS)
	}
	if b := u.Buckets[0]; b.In != 150000 || b.Out != 15000 || b.Turns != 1 || b.Future {
		t.Errorf("midnight's hour: %+v; want the turn and its sub-agent's tokens, one turn", b)
	}
	if b := u.Buckets[13]; b.In != 148000 || b.Out != 20000 || b.Turns != 1 {
		t.Errorf("13:00: %+v", b)
	}
	if u.Buckets[15].Future || !u.Buckets[16].Future || u.Buckets[16].In != 0 {
		t.Errorf("the hour under way is not to come, and the next is, with nothing in it: %+v %+v", u.Buckets[15], u.Buckets[16])
	}
	if len(u.Week) != 7 || u.Week[6].In != 300000 || u.Week[5].In != 8000 || u.Week[0].In != 40000 || u.Week[6].Turns != 3 || !u.Week[0].Start.Equal(time.Date(2026, 11, 29, 0, 0, 0, 0, ovZone)) {
		t.Errorf("the week: %+v", u.Week)
	}

	u = ovSummarize(ovRuns(), 7, ovNow)
	if len(u.Buckets) != 7 || u.In != 348000 || u.Out != 39000 || u.Turns != 5 || u.Failed != 1 || u.Buckets[6].In != 300000 || u.Buckets[5].Turns != 1 || u.Buckets[0].Out != 4000 {
		t.Errorf("7 days: %d in, %d out, %d turns, %d failed, buckets %+v", u.In, u.Out, u.Turns, u.Failed, u.Buckets)
	}
	u = ovSummarize(ovRuns(), 30, ovNow)
	if len(u.Buckets) != 30 || u.In != 357000 || u.Turns != 6 || u.Buckets[21].In != 9000 || !u.Buckets[0].Start.Equal(time.Date(2026, 11, 6, 0, 0, 0, 0, ovZone)) {
		t.Errorf("30 days: %d in, %d turns, first day %v, bucket 21 %+v", u.In, u.Turns, u.Buckets[0].Start, u.Buckets[21])
	}
	if got, want := ovSince(1, ovNow), time.Date(2026, 11, 29, 0, 0, 0, 0, ovZone); !got.Equal(want) {
		t.Errorf("a day's page reads from %v, want the week %v", got, want)
	}
	if got, want := ovSince(30, ovNow), time.Date(2026, 11, 6, 0, 0, 0, 0, ovZone); !got.Equal(want) {
		t.Errorf("a month's page reads from %v, want %v", got, want)
	}
}

func TestOvFormats(t *testing.T) {
	for n, want := range map[int]string{0: "0", 812: "812", 1000: "1K", 8400: "8.4K", 612000: "612K", 999400: "999K", 999600: "1M", 4077000: "4.08M", 250000: "250K", 2000000: "2M"} {
		if got := ovTokens(n); got != want {
			t.Errorf("ovTokens(%d) = %q, want %q", n, got, want)
		}
	}
	for n, want := range map[int]string{0: "0", 999: "999", 1180: "1,180", 1234567: "1,234,567"} {
		if got := ovCount(n); got != want {
			t.Errorf("ovCount(%d) = %q, want %q", n, got, want)
		}
	}
	for ms, want := range map[int64]string{400: "under a second", 22000: "22 s", 100000: "1 min 40 s", 3_900_000: "1 h 5 min"} {
		if got := ovDur(ms); got != want {
			t.Errorf("ovDur(%d) = %q, want %q", ms, got, want)
		}
	}
	for v, want := range map[int]int{1: 4, 5: 8, 168000: 200000, 200000: 200000, 200001: 400000, 954000: 1000000, 810000: 1000000, 799999: 800000} {
		if got := ovScale(v); got != want {
			t.Errorf("ovScale(%d) = %d, want %d", v, got, want)
		}
	}
}

// The chart is a bar an hour or a day, sized against a round scale, with
// the tallest bar's figure on it and each bar's in its tip and its row.
func TestOvChartOf(t *testing.T) {
	c := ovChartOf(ovSummarize(ovRuns(), 1, ovNow), 1, 3, 15)
	if c.Empty || c.Title != "Today, hour by hour" || len(c.Cols) != 24 || c.Note != "Most tokens at 13:00." {
		t.Fatalf("today's chart: %q, %d bars, note %q", c.Title, len(c.Cols), c.Note)
	}
	// 168,000 is the tallest: the scale is 200,000, a quarter each line.
	var ticks []string
	for _, tk := range c.Ticks {
		ticks = append(ticks, tk.Label)
	}
	if strings.Join(ticks, " ") != "0 50K 100K 150K 200K" || c.Ticks[0].Top != 200 || c.Ticks[4].Top != 24 {
		t.Errorf("the scale: %v, from %d up to %d", ticks, c.Ticks[0].Top, c.Ticks[4].Top)
	}
	peak := c.Cols[13]
	if peak.In != 130 || peak.Out != 18 || peak.Label != "168K · $0.74" || peak.Side != "" || peak.Tip != "13:00: 1 task, 148K in, 20K out, about $0.74" || peak.Cost != "$0.74" {
		t.Errorf("the tallest bar: %+v", peak)
	}
	if c.Cols[0].X != "00" || c.Cols[1].X != "" || c.Cols[3].X != "03" || c.Cols[0].Label != "" || c.Cols[0].Name != "00:00" || c.Cols[0].InText != "150K" {
		t.Errorf("midnight's bar: %+v", c.Cols[0])
	}
	if f := c.Cols[16]; !f.Future || f.Tip != "16:00: not yet" || f.In != 0 || f.Out != 0 {
		t.Errorf("an hour to come: %+v", f)
	}
	// 2,000 tokens of 200,000 would be under a pixel: a bar that has any is seen.
	if c.Cols[15].In != 2 {
		t.Errorf("a small hour's bar is %d px, want 2", c.Cols[15].In)
	}

	// No rates: no cost anywhere.
	c = ovChartOf(ovSummarize(ovRuns(), 7, ovNow), 7, 0, 0)
	last := c.Cols[6]
	if c.Title != "Tokens by day, last 7 days" || last.Label != "335K" || last.Side != "r" || last.Cost != "" || strings.Contains(last.Tip, "$") || last.X != "Dec 5" || c.Cols[0].X != "Nov 29" || c.Note != "Most tokens on Dec 5." {
		t.Errorf("7 days with no rates: %q, last bar %+v, first label %q, note %q", c.Title, last, c.Cols[0].X, c.Note)
	}
	// A month names every fifth day, the last one among them.
	c = ovChartOf(ovSummarize(ovRuns(), 30, ovNow), 30, 0, 0)
	if c.Cols[29].X != "Dec 5" || c.Cols[28].X != "" || c.Cols[24].X != "Nov 30" || c.Cols[4].X != "Nov 10" {
		t.Errorf("a month's labels: %q %q %q %q", c.Cols[29].X, c.Cols[28].X, c.Cols[24].X, c.Cols[4].X)
	}
	if c := ovChartOf(ovSummarize(nil, 7, ovNow), 7, 3, 15); !c.Empty || len(c.Cols) != 0 {
		t.Errorf("a range with no runs draws %d bars", len(c.Cols))
	}
}

func overviewServer(runs func(context.Context, time.Time) ([]runtrace.Brief, error), in, out float64) *Server {
	s := New(Config{}, nil, nil, nil, nil, nil)
	s.usageNow = func() time.Time { return ovNow }
	s.SetUsage(runs, func() (float64, float64) { return in, out })
	return s
}

// The page for a day: the range's figures with the week's beside them, the
// chart with its table, the in and out bar, and what happened, newest
// first, in the page's words, each line a link into Logs. A turn is a
// "task" on the page.
func TestOverview_Page(t *testing.T) {
	var asked time.Time
	s := overviewServer(func(_ context.Context, since time.Time) ([]runtrace.Brief, error) {
		asked = since
		return ovRuns(), nil
	}, 3, 15)
	body := get(t, s, "/").Body.String()
	if !asked.Equal(time.Date(2026, 11, 29, 0, 0, 0, 0, ovZone)) {
		t.Errorf("the page read the runs from %v", asked)
	}
	for _, want := range []string{
		`<a href="/?range=1d" class="on" aria-current="true">1 day</a>`, `<a href="/?range=7d">7 days</a>`, `<a href="/?range=30d">30 days</a>`,
		`<div class="stat-label">Tokens today</div>`, `<div class="stat-value">335K</div>`, `387K in the last 7 days.`,
		`<div class="stat-label">Estimated cost today</div>`, `<div class="stat-value">$1.43</div>`, `$1.63 in the last 7 days.`,
		`<div class="stat-label">Tasks today</div>`, `<div class="stat-value">3</div>`, `1 failed. 1 min 1 s a task on average.`,
		`<div class="card-head">Today, hour by hour</div>`, `Most tokens at 13:00. Cost uses your rates. <a href="/agents#limits">See them</a>`,
		`title="13:00: 1 task, 148K in, 20K out, about $0.74"><span class="">168K · $0.74</span><b class="out" style="height:18px"></b><b style="height:130px"></b>`,
		`<summary>Show the numbers</summary>`, `<tr><td>13:00</td><td>1</td><td>148K</td><td>20K</td><td>$0.74</td></tr>`,
		`aria-label="300K input tokens and 35K output tokens"`, `<span style="flex-grow:300000"></span><span class="out" style="flex-grow:35000"></span>`,
		`<div class="card-head">What happened today</div>`,
		`href="/logs?q=trace%3At-c"><span class="ov-when">15:02</span><span class="ov-tag"><span class="pill">Terminal chat</span></span><span class="ov-what">Running since 15:02</span><span class="ov-meta dim">2K tokens · $0.01</span>`,
		`<span class="pill err">Scheduled job</span></span><span class="ov-what">Failed after 1 min 40 s: timeout</span><span class="ov-meta dim">168K tokens · $0.74</span>`,
		`<span class="pill">Sub-agent</span></span><span class="ov-what">Researcher: finished in 9 s</span><span class="ov-meta dim">1 tool call · 55K tokens · $0.22</span>`,
		`<span class="pill">Dashboard chat</span></span><span class="ov-what">Finished in 22 s</span><span class="ov-meta dim">14 tool calls · 110K tokens · $0.45</span>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the day's page lacks %q", want)
		}
	}
	// Yesterday's turn, a week-old one and the one after now are not today's;
	// an hour to come has no row.
	for _, not := range []string{"t-yd", "t-wk", "t-next", "<td>16:00</td>", "No rates set"} {
		if strings.Contains(body, not) {
			t.Errorf("the day's page shows %q", not)
		}
	}
	if i, j := strings.Index(body, "t-c"), strings.Index(body, "t-a"); i < 0 || j < i {
		t.Error("what happened is not newest first")
	}

	body = get(t, s, "/?range=7d").Body.String()
	for _, want := range []string{
		`<a href="/?range=7d" class="on" aria-current="true">7 days</a>`, `<div class="stat-label">Tokens in the last 7 days</div>`, `<div class="stat-value">387K</div>`, `335K today.`,
		`<div class="stat-label">Tasks in the last 7 days</div>`, `<div class="stat-value">5</div>`,
		`<div class="card-head">Tokens by day, last 7 days</div>`, `<div class="card-head">Latest in the last 7 days</div>`,
		`<span class="ov-when">Dec 4 23:59</span><span class="ov-tag"><span class="pill">Message</span></span><span class="ov-what">Stopped early after 4 s</span>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the week's page lacks %q", want)
		}
	}
	if !strings.Contains(get(t, s, "/?range=30d").Body.String(), `<div class="card-head">Tokens by day, last 30 days</div>`) ||
		!strings.Contains(get(t, s, "/?range=nonsense").Body.String(), `<div class="stat-label">Tokens today</div>`) {
		t.Error("a month's page is not a month's, or a range the page does not know is not a day")
	}
}

// With no rate set there is no cost: the tile says so and where to set one,
// and nothing on the page shows a dollar.
func TestOverview_NoRatesNoCost(t *testing.T) {
	body := get(t, overviewServer(func(context.Context, time.Time) ([]runtrace.Brief, error) { return ovRuns(), nil }, 0, 0), "/").Body.String()
	if !strings.Contains(body, "No rates set") || !strings.Contains(body, `<a href="/agents#limits">Where to set it</a>`) || regexp.MustCompile(`\$[0-9]`).MatchString(body) || strings.Contains(body, "Estimated cost</th>") || strings.Contains(body, "Cost uses your rates") {
		t.Errorf("no rates:\n%s", body)
	}
	if !strings.Contains(body, `<span class="ov-meta dim">14 tool calls · 110K tokens</span>`) {
		t.Error("a line of what happened lost its tool calls and tokens with the cost")
	}
}

// Without run records the page still stands, with no figures; with none in
// the range it says so; and one that can't be read shows a plain error.
func TestOverview_NoFiguresStates(t *testing.T) {
	bare := get(t, New(Config{}, nil, nil, nil, nil, nil), "/").Body.String()
	for _, not := range []string{"Tokens today", "hour by hour", "What happened", "Tokens in and out"} {
		if strings.Contains(bare, not) {
			t.Errorf("a page with no run records shows %q", not)
		}
	}
	if !strings.Contains(bare, "Needs you") || !strings.Contains(bare, "healthy") || !strings.Contains(bare, "What it may do") {
		t.Error("a page with no run records lost its other cards")
	}
	empty := get(t, overviewServer(noRuns, 3, 15), "/").Body.String()
	for _, want := range []string{`<div class="empty">No tasks in this range yet.</div>`, `<div class="empty">Nothing yet.</div>`, `<div class="stat-value">0</div>`, "None yet.", `<div class="stat-value">$0.00</div>`} {
		if !strings.Contains(empty, want) {
			t.Errorf("a range with no runs lacks %q", want)
		}
	}
	if strings.Contains(empty, "Tokens in and out") || strings.Contains(empty, "ov-chart") {
		t.Error("a range with no runs draws a chart or an in and out bar")
	}
	failed := get(t, overviewServer(func(context.Context, time.Time) ([]runtrace.Brief, error) { return nil, errors.New(rawStoreClosed) }, 3, 15), "/").Body.String()
	if !strings.Contains(failed, "Couldn&#39;t read the run records. Reload the page to try again.") || strings.Contains(failed, rawStoreClosed) || strings.Contains(failed, "Tokens today") {
		t.Errorf("run records that can't be read:\n%s", failed)
	}
}

// What happened also holds the log book's alerts, the approvals a person
// answered and the fleet's links, each in the page's words: the record's own
// message is for the log book, and an approval a standing setting gave is
// every call, not news.
func TestOverview_FeedSaysTheLogBooksEventsInItsOwnWords(t *testing.T) {
	_, hub, st := logsBook(t)
	s := overviewServer(noRuns, 0, 0)
	s.SetLogs(hub)
	s.SetSafety(&fakeSafety{perms: []control.PermissionInfo{{Category: "exec", Title: "Run commands"}}}, nil)
	at := func(h, m int) time.Time { return ovAt(5, h, m) }
	f := func(kv ...string) (out []event.Field) {
		for i := 0; i < len(kv); i += 2 {
			out = append(out, event.Field{Key: kv[i], Value: kv[i+1]})
		}
		return out
	}
	commit(t, st,
		event.Event{Log: "alerts", ID: 1001, Level: event.Warning, Time: at(11, 26), Msg: "Alert disk: system/4 critical: RAW ALERT TEXT", Data: f("rule", "disk")},
		event.Event{Log: "security", ID: 4102, Time: at(13, 47), Msg: "Approval granted once: os_exec (exec)", Data: f("category", "exec", "grant", "once", "via", "operator")},
		event.Event{Log: "security", ID: 4102, Time: at(13, 48), Msg: "Approval granted always: os_exec (exec)", Data: f("category", "exec", "grant", "always", "via", "mode")},
		event.Event{Log: "security", ID: 4102, Time: at(13, 50), Msg: "Approval granted session: web_post (web)", Data: f("category", "web", "grant", "session", "via", "operator")},
		event.Event{Log: "security", ID: 4103, Level: event.Warning, Time: at(14, 5), Msg: "Approval denied: os_exec (exec)", Data: f("category", "exec", "via", "operator")},
		event.Event{Log: "fleet", ID: 1102, Time: at(3, 10), Msg: "Machine studio disconnected: read tcp 10.0.0.2: reset", Data: f("name", "studio", "why", "reset")},
		event.Event{Log: "fleet", ID: 1101, Time: at(3, 40), Msg: "Machine studio connected from 10.0.0.2:5000", Data: f("name", "studio", "remote", "10.0.0.2:5000")},
		event.Event{Log: "fleet", ID: 1101, Time: ovAt(4, 22, 0), Msg: "Machine old connected from 10.0.0.3:5000", Data: f("name", "old")},
	)
	body := get(t, s, "/").Body.String()
	for _, want := range []string{
		`<span class="pill err">Alert</span></span><span class="ov-what">An alert fired: disk</span>`,
		`<span class="pill">Approval</span></span><span class="ov-what">Allowed once: Run commands</span>`,
		`<span class="ov-what">Allowed for the rest of this session: an action</span>`,
		`<span class="pill run">Approval</span></span><span class="ov-what">Refused: Run commands</span>`,
		`<span class="pill run">Fleet</span></span><span class="ov-what">studio disconnected</span>`,
		`<span class="pill">Fleet</span></span><span class="ov-what">studio connected</span>`,
		`<a class="ov-ev" href="/logs/event/`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("what happened lacks %q", want)
		}
	}
	// (The newest alert's message is the Agent card's tip, as it always was.)
	for _, not := range []string{"RAW ALERT TEXT</span>", "os_exec", "10.0.0.2", "reset", "from now on", "old connected"} {
		if strings.Contains(body, not) {
			t.Errorf("what happened shows %q: a record's own words, a standing setting's approval, or yesterday's", not)
		}
	}
	if i, j := strings.Index(body, "Refused: Run commands"), strings.Index(body, "An alert fired"); i < 0 || j < i {
		t.Error("what happened is not newest first across turns and events")
	}
}

// "Needs you" lists what waits, each with where to answer it: approvals, a
// model that can't be reached, alerts, a remote service whose sign-in died,
// an update's notices and skills to review.
func TestOverview_NeedsYou(t *testing.T) {
	s := New(Config{}, nil, nil, nil, nil, nil)
	s.SetApprovals(&fakeApprovals{pending: []PendingApproval{{ID: "a"}}})
	s.SetMCP(&fakeMCPCtl{servers: []MCPServerView{{Label: "mcp:atlassian", Enabled: true, NeedsReauth: true}, {Label: "mcp:fine", Enabled: true}}})
	s.SetSkills(&fakeSkillCtl{skills: []SkillView{{Name: "a", Status: "proposed"}, {Name: "b", Status: "proposed"}, {Name: "c", Status: "live"}}})
	body := get(t, s, "/").Body.String()
	for _, want := range []string{
		`<span class="ov-dot warn" aria-hidden="true"></span><span>1 action is waiting for your OK</span> <a href="/safety">Answer</a>`,
		`<span class="ov-dot err" aria-hidden="true"></span><span>atlassian needs a new sign-in</span> <a href="/mcp">Reconnect</a>`,
		`<span>2 new skills are waiting for your OK</span> <a href="/skills">Review</a>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("Needs you lacks %q", want)
		}
	}
	if strings.Contains(body, "fine needs") || strings.Contains(body, `<span class="dim">Nothing needs you right now.</span>`) {
		t.Error("Needs you lists a service that is signed in, or says nothing waits")
	}
}

// The fleet's card is for a master that holds its fleet: a dot a confirmed
// machine, the ones online first, and the others by name.
func TestOverview_FleetCard(t *testing.T) {
	s := New(Config{}, nil, nil, nil, nil, nil)
	fleet := FleetView{Master: true, Here: true, Machines: []FleetMachine{
		{ID: "1", Name: "studio", State: "confirmed"}, {ID: "2", Name: "r640", State: "confirmed", Online: true},
		{ID: "3", Name: "kali", State: "confirmed", Online: true}, {ID: "4", Name: "new", State: "pending"}, {ID: "5", Name: "gone", State: "revoked"},
	}}
	s.SetFleet(&fakeFleet{view: fleet})
	body := get(t, s, "/").Body.String()
	if !strings.Contains(body, `<span class="ov-dot ok" aria-hidden="true"></span><span class="ov-dot ok" aria-hidden="true"></span><span class="ov-dot off" aria-hidden="true"></span><span>2 of 3 machines online</span>`) ||
		!strings.Contains(body, `Offline: studio</div>`) {
		t.Errorf("the fleet's card:\n%s", body)
	}
	fleet.Here = false
	s.SetFleet(&fakeFleet{view: fleet})
	if strings.Contains(get(t, s, "/").Body.String(), "machines online") {
		t.Error("a Tenant that does not hold the fleet says which machines are online")
	}
}

// The harness: a busy day with long names, and run records that can't be read.
func init() {
	harnessFakes = append(harnessFakes, func(s *Server, mode fakeMode) {
		s.SetUsage(func(context.Context, time.Time) ([]runtrace.Brief, error) {
			if mode == failing {
				return nil, errors.New(rawStoreClosed)
			}
			var runs []runtrace.Brief
			now := time.Now()
			for i := range 40 {
				r := runtrace.Brief{TraceID: longName(i), Source: []string{"tui", "cron", "relay", "dashboard"}[i%4], StartedAt: now.Add(-time.Duration(i) * 7 * time.Hour),
					PromptTokens: 90000 * (i%5 + 1), CompletionTokens: 9000 * (i%3 + 1), ToolCalls: i, LatencyMS: int64(40000 * (i + 1)), Outcome: []string{"success", "error", "partial"}[i%3], ErrorClass: longName(i + 40)}
				if i%4 == 3 {
					r.ParentTraceID, r.AgentID = longName(i-1), longName(i+80)
				}
				runs = append(runs, r)
			}
			return runs, nil
		}, func() (float64, float64) { return 3, 15 })
	})
	harnessPages = append(harnessPages, "/?range=7d", "/?range=30d")
}
