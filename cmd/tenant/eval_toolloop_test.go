package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"tenant/internal/eval"
	"tenant/internal/model"
)

// Every tool-loop task passes its own gate on what its fixtures say, reached
// the way a correct agent would reach it: each task's calls (with their
// arguments) and answer go through the eval's real scoring (TEN-684). A change
// to the data or a task that one correct run could no longer pass fails here,
// not in a model run.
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
	if len(tasks) != 14 {
		t.Fatalf("%d tool-loop tasks", len(tasks))
	}
	for _, task := range h.FilterSubset(eval.SubsetFull) {
		if task.Subset == eval.SubsetToolLoop {
			t.Fatalf("full runs %s, which needs the tool-loop fixtures", task.ID)
		}
	}
	for _, task := range tasks {
		scored := *task
		scored.Fixture = &eval.Fixture{ToolCalls: made[task.ID], Response: answers[task.ID]}
		if res := eval.ScoreFixture(&scored); !res.Passed {
			t.Errorf("%s fails on a correct run of its fixtures: %v", task.ID, res.Failures)
		}
		// tl-14's skill must be long enough to be indexed, not inlined (TEN-688).
		if task.ID == "tl-14-skill-long-hold" && (len(task.InjectedSkills) != 1 || len([]rune(task.InjectedSkills[0].Recipe)) < 900) {
			t.Errorf("tl-14 injects %d skills, or its body is not well over 600 characters", len(task.InjectedSkills))
		}
	}
}

// The tool-loop eval answers the guard's sensitive-egress question yes only
// for a call to one of the fixture connector's own tools: a lookalike name, any
// other tool and any other question are refused, and outside the subset there
// is no approver at all (TEN-684).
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

// stubSurface is an empty eval tool surface.
type stubSurface struct{}

func (*stubSurface) Get(string) (model.ToolSpec, bool) { return model.ToolSpec{}, false }
func (*stubSurface) Search(context.Context, []float32, int) ([]model.ToolSpec, error) {
	return nil, nil
}
func (*stubSurface) All() []model.ToolSpec { return nil }
func (*stubSurface) Dispatch(context.Context, model.ToolCall) (string, bool, error) {
	return "", true, nil
}

// A task that injects skills is given skill_read, which serves them by name;
// one that injects none is not (TEN-688).
func TestEvalSkillReadOnlyForTasksWithSkills(t *testing.T) {
	ctx := context.Background()
	withSkills := &eval.Task{InjectedSkills: []eval.InjectedSkill{{Name: "hold", Description: "d", Recipe: "the steps"}}}
	for _, c := range []struct {
		task *eval.Task
		want bool
	}{{withSkills, true}, {&eval.Task{}, false}, {nil, false}} {
		tr, err := openEvalTask(ctx, "eval-x", c.task, &stubSurface{}, nil, "")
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
