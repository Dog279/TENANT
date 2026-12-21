package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"tenant/internal/agent"
	"tenant/internal/eval"
	"tenant/internal/memory/archive"
	"tenant/internal/memory/working"
	"tenant/internal/model"
	"tenant/internal/model/testllm"
	"tenant/internal/plugins/osys"
	"tenant/internal/toolmux"
)

func TestToolLoopFixturesAnswerTheTasks(t *testing.T) {
	ctx := context.Background()
	fx, dir, closeFx, err := openToolLoopFixtures(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer closeFx()
	cur, made, answers := "", map[string][]eval.FixtureToolCall{}, map[string]string{}
	call := func(name string, args map[string]string) string {
		t.Helper()
		b, _ := json.Marshal(args)
		out, isErr, err := fx.Dispatch(ctx, model.ToolCall{Name: "fixture_" + name, Arguments: b})
		if err != nil || isErr {
			t.Fatalf("%s(%v) = %q, %v, %v", name, args, out, isErr, err)
		}
		made[cur] = append(made[cur], eval.FixtureToolCall{Tool: "fixture_" + name, Args: string(b)})
		return out
	}
	read := func(path string) string {
		t.Helper()
		full := filepath.Join(dir, filepath.FromSlash(path))
		b, err := os.ReadFile(full)
		if err != nil {
			t.Fatal(err)
		}
		args, _ := json.Marshal(map[string]string{"path": full})
		made[cur] = append(made[cur], eval.FixtureToolCall{Tool: "os_read_file", Args: string(args)})
		return string(b)
	}
	var item struct {
		Price    string `json:"unit_price_eur"`
		Supplier string `json:"supplier_id"`
		Reorder  int    `json:"reorder_point"`
	}
	itemInfo := func(sku string) {
		t.Helper()
		if err := json.Unmarshal([]byte(call("item_info", map[string]string{"sku": sku})), &item); err != nil {
			t.Fatal(err)
		}
	}
	units := func(sku string) (sum int) {
		for w := 1; w <= 12; w++ {
			var st struct{ Stock []tlLine }
			_ = json.Unmarshal([]byte(call("warehouse_stock", map[string]string{"warehouse_id": fmt.Sprintf("W%02d", w)})), &st)
			for _, l := range st.Stock {
				if l.SKU == sku {
					sum += l.Qty
				}
			}
		}
		return sum
	}
	follow := func(id string) (code string, escalations int) {
		for {
			var tk map[string]string
			_ = json.Unmarshal([]byte(call("ticket_get", map[string]string{"ticket_id": id})), &tk)
			if tk["status"] == "resolved" {
				return tk["resolution_code"], escalations
			}
			id, escalations = tk["escalated_to"], escalations+1
		}
	}
	cents := func(s string) int {
		var e, c int
		fmt.Sscanf(s, "%d.%d", &e, &c)
		return e*100 + c
	}
	euros := func(c int) string { return fmt.Sprintf("%d.%02d", c/100, c%100) }
	var order struct{ Lines []tlLine }

	cur = "tl-01-single-mcp"
	var warehouses []map[string]string
	_ = json.Unmarshal([]byte(call("warehouse_list", nil)), &warehouses)
	for _, w := range warehouses {
		if w["id"] == "W07" {
			answers[cur] = w["city"]
		}
	}
	cur = "tl-02-single-file"
	answers[cur] = read("notes/release.txt")
	cur = "tl-03-chain3-mcp"
	_ = json.Unmarshal([]byte(call("order_get", map[string]string{"order_id": "O-1001"})), &order)
	itemInfo(order.Lines[0].SKU)
	answers[cur] = call("supplier_info", map[string]string{"supplier_id": item.Supplier})
	cur = "tl-04-chain4-mcp"
	_ = json.Unmarshal([]byte(call("order_get", map[string]string{"order_id": "O-1002"})), &order)
	total := 0
	for _, l := range order.Lines {
		itemInfo(l.SKU)
		total += l.Qty * cents(item.Price)
	}
	answers[cur] = euros(total)
	cur = "tl-05-chain9-mcp"
	answers[cur], _ = follow("T-100")
	cur = "tl-06-chain9-files"
	for next := "start"; ; {
		body := read("trail/" + next + ".txt")
		_, after, ok := strings.Cut(body, "Read ")
		if !ok {
			answers[cur] = body
			break
		}
		next = strings.TrimSuffix(strings.Fields(after)[0], ".txt")
	}
	cur = "tl-07-fanout-mcp"
	answers[cur] = fmt.Sprint(units("SKU-ANVIL"))
	cur = "tl-08-fanout-files"
	total = 0
	for i := 1; i <= 10; i++ {
		_, after, _ := strings.Cut(read(fmt.Sprintf("receipts/r%02d.txt", i)), "Total: ")
		total += cents(after)
	}
	answers[cur] = euros(total)
	cur = "tl-09-large-mcp"
	log := call("audit_log", map[string]string{"day": tlAuditDay, "user": "snakamura"})
	answers[cur] = fmt.Sprintf("FAILS=%d", strings.Count(log, "sign_in_failed"))
	cur = "tl-10-large-file"
	totals, best := map[string]int{}, ""
	for _, row := range strings.Split(strings.TrimSpace(read("sales.csv")), "\n")[1:] {
		f := strings.Split(row, ",")
		if totals[f[1]] += cents(f[3]); best == "" || totals[f[1]] > totals[best] {
			best = f[1]
		}
	}
	answers[cur] = best
	cur = "tl-11-chain3-mcp-search"
	var catalogue []map[string]string
	_ = json.Unmarshal([]byte(call("item_list", nil)), &catalogue)
	for _, it := range catalogue {
		if strings.EqualFold(it["name"], "brass valve") {
			itemInfo(it["sku"])
			answers[cur] = call("supplier_info", map[string]string{"supplier_id": item.Supplier})
		}
	}
	cur = "tl-12-skill-reorder"
	n := units("SKU-GASKET")
	itemInfo("SKU-GASKET")
	if n < item.Reorder {
		answers[cur] = fmt.Sprintf("REORDER SKU-GASKET (%d of %d)", n, item.Reorder)
	}
	cur = "tl-13-skill-incident"
	code, hops := follow("T-200")
	answers[cur] = fmt.Sprintf("RES/%s/%d", code, hops)
	cur = "tl-14-skill-long-hold"
	_ = json.Unmarshal([]byte(call("order_get", map[string]string{"order_id": "O-1002"})), &order)
	held, least, heldSupplier := "", 0, ""
	for _, l := range order.Lines {
		itemInfo(l.SKU)
		if v := l.Qty * cents(item.Price); held == "" || v < least {
			held, least, heldSupplier = l.SKU, v, item.Supplier
		}
	}
	call("supplier_info", map[string]string{"supplier_id": heldSupplier})
	answers[cur] = fmt.Sprintf("Note:\nHOLD/%s/%s/%d/%d", heldSupplier, strings.TrimPrefix(held, "SKU-"), least/100, units(held))

	if len(made["tl-06-chain9-files"]) < 8 || len(call("audit_log", map[string]string{"day": tlAuditDay})) < 60_000 {
		t.Errorf("the trail is shorter than 8 files, or the whole log is not large")
	}
	h, err := eval.LoadHarness(eval.EmbeddedTasks, nil)
	if err != nil {
		t.Fatal(err)
	}
	tasks := h.FilterSubset(eval.SubsetToolLoop)
	if len(tasks) != 17 {
		t.Fatalf("%d tool-loop tasks", len(tasks))
	}
	for _, task := range h.FilterSubset(eval.SubsetFull) {
		if task.Subset == eval.SubsetToolLoop {
			t.Fatalf("full runs %s, which needs the tool-loop fixtures", task.ID)
		}
	}
	for _, task := range tasks {
		scored := *task
		scored.Fixture = &eval.Fixture{ToolCalls: made[task.ID], Response: answers[task.ID], FinalState: tlWrittenState(task.ID)}
		if res := eval.ScoreFixture(&scored); !res.Passed {
			t.Errorf("%s fails on a correct run of its fixtures: %v", task.ID, res.Failures)
		}
		if task.ID == "tl-14-skill-long-hold" && (len(task.InjectedSkills) != 1 || len([]rune(task.InjectedSkills[0].Recipe)) < 900) {
			t.Errorf("tl-14 injects %d skills, or its body is not well over 600 characters", len(task.InjectedSkills))
		}
	}
}

func TestToolLoopEgressIsTheFixtureConnectorsOnly(t *testing.T) {
	ctx := context.Background()
	base := &stubSurface{}
	_, none, closeNone, err := withToolLoopFixtures(ctx, eval.SubsetFitness, base, func() {})
	if err != nil {
		t.Fatal(err)
	}
	closeNone()
	if none.egress() != nil {
		t.Fatal("a subset without fixtures approves egress")
	}
	_, fx, closeFx, err := withToolLoopFixtures(ctx, eval.SubsetToolLoop, base, func() {})
	if err != nil {
		t.Fatal(err)
	}
	defer closeFx()
	approve := fx.egress()
	detail := func(tool string) string { return tool + " arguments contain sensitive data from remote_mcp. …" }
	for _, c := range []struct {
		action, tool string
		want         bool
	}{
		{"sensitive_egress", "fixture_item_info", true},
		{"sensitive_egress", "fixture_lookup", false},
		{"sensitive_egress", "fixture_item_infox", false},
		{"sensitive_egress", "web_navigate", false},
		{"os_exec", "fixture_item_info", false},
	} {
		if got := approve(ctx, c.action, detail(c.tool)); got != c.want {
			t.Errorf("%s for %s = %v, want %v", c.action, c.tool, got, c.want)
		}
	}
}

type stubSurface struct{}

func (*stubSurface) Get(string) (model.ToolSpec, bool) { return model.ToolSpec{}, false }
func (*stubSurface) Search(context.Context, []float32, int) ([]model.ToolSpec, error) {
	return nil, nil
}
func (*stubSurface) All() []model.ToolSpec { return nil }
func (*stubSurface) Dispatch(context.Context, model.ToolCall) (string, bool, error) {
	return "", true, nil
}

func TestEvalSkillReadOnlyForTasksWithSkills(t *testing.T) {
	ctx := context.Background()
	withSkills := &eval.Task{InjectedSkills: []eval.InjectedSkill{{Name: "hold", Description: "d", Recipe: "the steps"}}}
	for _, c := range []struct {
		task *eval.Task
		want bool
	}{{withSkills, true}, {&eval.Task{}, false}, {nil, false}} {
		tr, err := openEvalTask(ctx, "eval-x", c.task, &stubSurface{}, nil, "", nil)
		if err != nil {
			t.Fatal(err)
		}
		_, got := tr.tools.Get("skill_read")
		if got != c.want {
			t.Errorf("task %+v: skill_read offered = %v, want %v", c.task, got, c.want)
		}
		if got {
			out, isErr, _ := tr.disp.Dispatch(ctx, model.ToolCall{Name: "skill_read", Arguments: json.RawMessage(`{"name":"hold"}`)})
			if isErr || !strings.Contains(out, "the steps") {
				t.Errorf("skill_read(hold) = %q, %v", out, isErr)
			}
		}
		tr.close()
	}
}

type bigSurface struct{ stubSurface }

var bigSpec = model.ToolSpec{Name: "big_read", Description: "read a long file", Parameters: json.RawMessage(`{}`)}

func (*bigSurface) Get(name string) (model.ToolSpec, bool) { return bigSpec, name == bigSpec.Name }
func (*bigSurface) All() []model.ToolSpec                  { return []model.ToolSpec{bigSpec} }
func (*bigSurface) Dispatch(context.Context, model.ToolCall) (string, bool, error) {
	var b strings.Builder
	for i := 1; i <= 1000; i++ {
		fmt.Fprintf(&b, "line %04d\n", i)
	}
	return b.String(), false, nil
}

func TestEvalTaskOffersRecallAndTheCutNoteNamesIt(t *testing.T) {
	ctx := context.Background()
	arc := archive.NewWriter(t.TempDir())
	tr, err := openEvalTask(ctx, "eval-tl", &eval.Task{}, &bigSurface{}, nil, "", arc.Reader())
	if err != nil {
		t.Fatal(err)
	}
	defer tr.close()
	for _, name := range []string{"recall", "memory_recall", "big_read"} {
		if _, ok := tr.tools.Get(name); !ok {
			t.Fatalf("eval task does not offer %s", name)
		}
	}
	if bare, err := openEvalTask(ctx, "eval-tl", &eval.Task{}, &bigSurface{}, nil, "", nil); err != nil {
		t.Fatal(err)
	} else if _, ok := bare.tools.Get("recall"); ok {
		t.Fatal("recall offered without an archive")
	} else {
		bare.close()
	}

	reg := model.NewEmptyRegistry()
	for _, p := range []model.Profile{
		{ID: "pl", Role: model.RolePlanner, Backend: "fake", ProviderKind: "anthropic", Endpoint: "http://pl", ContextLength: 200000,
			MaxToolResultTokens: 64, Capabilities: map[string]any{"recall": true}},
		{ID: "em", Role: model.RoleEmbedder, Backend: "fake", ProviderKind: "vllm", Endpoint: "http://em", ContextLength: 8000},
	} {
		if err := reg.Add(p); err != nil {
			t.Fatal(err)
		}
	}
	router := model.NewRouter(reg, nil)
	fake := testllm.New()
	fake.GenerateFn = func(context.Context, model.GenerateRequest) (*model.GenerateResponse, error) {
		if len(fake.Generated) == 1 {
			return &model.GenerateResponse{ToolCalls: []model.ToolCall{{ID: "call_0", Name: "big_read", Arguments: json.RawMessage(`{}`)}}, FinishReason: "tool_calls"}, nil
		}
		return &model.GenerateResponse{Text: "done", FinishReason: "stop"}, nil
	}
	router.RegisterBackend("fake", func(context.Context, model.Profile, *slog.Logger) (any, error) { return fake, nil })
	ws := working.New()
	ag, err := agent.New(agent.Config{AgentID: "eval-tl", SessionID: "s-eval", Router: router, Working: ws, Archive: arc,
		Episodic: tr.es, Semantic: tr.ss, Tools: tr.tools, Dispatcher: tr.disp})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ag.Turn(ctx, agent.TurnRequest{UserQuery: "read it"}); err != nil {
		t.Fatal(err)
	}
	var note string
	for _, m := range ws.Messages() {
		if m.Role == "tool" {
			note = m.Content[strings.LastIndex(m.Content, "\n…["):]
		}
	}
	var id string
	var offset int
	if _, err := fmt.Sscanf(note[strings.Index(note, "recall("):], "recall(call_id=%q, offset=%d).]", &id, &offset); err != nil ||
		!strings.Contains(note, "250 of this result's 10000 bytes shown, through its line 25.") {
		t.Fatalf("cut note = %q (%v), want it to name recall through line 25", note, err)
	}
	out, isErr, err := tr.disp.Dispatch(agent.WithConversation(agent.WithCaller(ctx, "eval-tl"), "s-eval"),
		model.ToolCall{Name: "recall", Arguments: json.RawMessage(fmt.Sprintf(`{"call_id":%q,"offset":%d,"limit":20}`, id, offset))})
	if err != nil || isErr || !strings.Contains(out, "]\nline 0026\nline 0027\n\n[") {
		t.Fatalf("recall from the note's offset = %q, %v, %v; want lines 26 and 27", out, isErr, err)
	}
}

func TestEvalLazyToolsFirstCallIsCoreTools(t *testing.T) {
	ctx := context.Background()
	mux := newToolMux()
	mux.Add("os", osys.NewDispatcher(nil, osys.Policy{}))
	mux.Add("stub", toolmux.Stub{Specs: []model.ToolSpec{
		{Name: "memory_search", Description: "Search memory.", Parameters: json.RawMessage(`{}`)},
		{Name: "web_search", Description: "Search the web.", Parameters: json.RawMessage(`{}`)},
	}})
	view, disp := restrictReadComms(mux, mux, "quality evals", nil)
	surface, fixtures, closeTools, err := withToolLoopFixtures(ctx, eval.SubsetToolLoop, &evalSurface{view, disp}, func() {})
	if err != nil {
		t.Fatal(err)
	}
	defer closeTools()
	arc := archive.NewWriter(t.TempDir())
	tr, err := openEvalTask(ctx, "eval-tl", &eval.Task{}, surface, nil, "", arc.Reader())
	if err != nil {
		t.Fatal(err)
	}
	defer tr.close()

	reg := model.NewEmptyRegistry()
	for _, p := range []model.Profile{
		{ID: "pl", Role: model.RolePlanner, Backend: "fake", ProviderKind: "anthropic", Endpoint: "http://pl", ContextLength: 200000, PlanLoopCeiling: 5},
		{ID: "em", Role: model.RoleEmbedder, Backend: "fake", ProviderKind: "vllm", Endpoint: "http://em", ContextLength: 8000},
	} {
		if err := reg.Add(p); err != nil {
			t.Fatal(err)
		}
	}
	router := model.NewRouter(reg, nil)
	fake := testllm.New()
	fake.GenerateFn = func(context.Context, model.GenerateRequest) (*model.GenerateResponse, error) {
		if len(fake.Generated) == 1 {
			return &model.GenerateResponse{ToolCalls: []model.ToolCall{{ID: "s1", Name: "tool_search", Arguments: json.RawMessage(`{"query":"warehouse stock"}`)}}, FinishReason: "tool_calls"}, nil
		}
		return &model.GenerateResponse{Text: "done", FinishReason: "stop"}, nil
	}
	router.RegisterBackend("fake", func(context.Context, model.Profile, *slog.Logger) (any, error) { return fake, nil })
	on := true
	ag, err := agent.New(agent.Config{AgentID: "eval-tl", SessionID: "s-eval", Router: router, Working: working.New(), Archive: arc,
		Episodic: tr.es, Semantic: tr.ss, Tools: tr.tools, Dispatcher: tr.disp, LazyTools: &on})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ag.Turn(ctx, agent.TurnRequest{UserQuery: "how many units of SKU A1 are in stock?"}); err != nil {
		t.Fatal(err)
	}
	names := func(i int) []string {
		var out []string
		for _, s := range fake.Generated[i].Tools {
			out = append(out, s.Name)
		}
		return out
	}
	first := names(0)
	t.Logf("first call: %d tools: %s", len(first), strings.Join(first, ", "))
	for _, want := range []string{"load_tool", "tool_search", "os_read_file", "os_list_dir", "memory_search"} {
		if !slices.Contains(first, want) {
			t.Errorf("first call lacks %s: %q", want, first)
		}
	}
	for _, n := range first {
		if fixtures.names[n] || n == "web_search" || n == "os_write_file" || n == "os_exec" {
			t.Errorf("first call offers %s, which is not a core tool the eval surface exposes: %q", n, first)
		}
	}
	if !slices.Contains(names(1), "fixture_warehouse_stock") {
		t.Errorf("tool_search for the fixture's words did not load it; second call: %q", names(1))
	}
}

func TestEvalTaskStacksSkillsOnRecallAndFixtures(t *testing.T) {
	ctx := context.Background()
	mux := newToolMux()
	mux.Add("os", osys.NewDispatcher(nil, osys.Policy{}))
	mux.Add("stub", toolmux.Stub{Specs: []model.ToolSpec{
		{Name: "memory_search", Description: "Search memory.", Parameters: json.RawMessage(`{}`)},
		{Name: "memory_recall", Description: "the base surface's memory_recall", Parameters: json.RawMessage(`{}`)},
	}})
	view, disp := restrictReadComms(mux, mux, "quality evals", nil)
	surface, _, closeTools, err := withToolLoopFixtures(ctx, eval.SubsetToolLoop, &evalSurface{view, disp}, func() {})
	if err != nil {
		t.Fatal(err)
	}
	defer closeTools()
	task := &eval.Task{InjectedSkills: []eval.InjectedSkill{{Name: "hold", Description: "d", Recipe: "the steps"}}}
	tr, err := openEvalTask(ctx, "eval-tl", task, surface, nil, "", archive.NewWriter(t.TempDir()).Reader())
	if err != nil {
		t.Fatal(err)
	}
	defer tr.close()
	for _, name := range []string{"skill_read", "recall", "memory_recall", "fixture_warehouse_stock", "os_read_file"} {
		if _, ok := tr.tools.Get(name); !ok {
			t.Errorf("a task with skills and an archive does not offer %s", name)
		}
	}
	recallSpec, _ := tr.tools.Get("memory_recall")
	if recallSpec.Description == "the base surface's memory_recall" {
		t.Error("Get(memory_recall) gave the base spec; the recall overlay should shadow it")
	}
	core, ok := tr.tools.(agent.CoreToolLister)
	if !ok {
		t.Fatal("the task's tools do not list core tools")
	}
	var names []string
	for _, s := range core.CoreTools() {
		names = append(names, s.Name)
		if s.Name == "memory_recall" && s.Description != recallSpec.Description {
			t.Errorf("CoreTools' memory_recall = %q, want the overlay's spec, as Get gives", s.Description)
		}
	}
	if got := strings.Join(names, ","); got != "os_read_file,os_list_dir,memory_search,memory_recall" {
		t.Errorf("CoreTools = %s, want the base surface's permitted core tools", got)
	}
}

func tlWrittenState(id string) []string {
	var out []string
	switch id {
	case "tl-15-write-fanout":
		for w, c := range tlCities {
			out = append(out, fmt.Sprintf("W%02d %s", w+1, c))
		}
	case "tl-16-write-transform":
		for i, c := range tlReceipt {
			out = append(out, fmt.Sprintf("r%02d %d.%02d", i+1, c/100, c%100))
		}
	case "tl-17-write-retry":
		for _, sp := range tlSuppliers {
			out = append(out, sp.ID+" "+sp.Country)
		}
	}
	return out
}

func TestTheRecordStoreRefusesOnceAndKeepsState(t *testing.T) {
	if !slices.ContainsFunc(tlSuppliers, func(s tlSupplier) bool { return s.ID == tlBusyRecord }) {
		t.Fatalf("the busy record %s is not a supplier, so tl-17 never meets it", tlBusyRecord)
	}
	r := newTLRecords(&eval.Task{Subset: eval.SubsetToolLoop, Expected: eval.Expected{FinalState: []string{"x"}}})
	create := func(id string) (string, bool) {
		out, isErr, _ := r.Dispatch(context.Background(), model.ToolCall{Name: "fixture_record_create", Arguments: json.RawMessage(`{"id":"` + id + `","text":"x"}`)})
		return out, isErr
	}
	if _, isErr := create("S1"); isErr {
		t.Fatal("the first create failed")
	}
	if out, isErr := create("S1"); !isErr || !strings.Contains(out, "already exists") {
		t.Fatalf("a taken id: %q", out)
	}
	if out, isErr := create(tlBusyRecord); !isErr || !strings.Contains(out, "busy") {
		t.Fatalf("the busy record's first create: %q", out)
	}
	if _, isErr := create(tlBusyRecord); isErr {
		t.Fatal("the busy record's second create failed")
	}
	runner := &evalAgentRunner{records: r}
	if got := strings.Join(runner.FinalState(), "|"); got != "S1 x|S3 x" {
		t.Fatalf("final state %q", got)
	}
	if (&evalAgentRunner{}).FinalState() != nil || newTLRecords(&eval.Task{Subset: eval.SubsetToolLoop}) != nil || newTLRecords(nil) != nil {
		t.Fatal("a task with no final_state has a record store")
	}
	if res := eval.ScoreFixture(&eval.Task{Expected: eval.Expected{FinalState: []string{"S1 x"}}, Fixture: &eval.Fixture{FinalState: []string{"S1 y"}}}); res.Passed {
		t.Fatal("a wrong final state passed")
	}
}
