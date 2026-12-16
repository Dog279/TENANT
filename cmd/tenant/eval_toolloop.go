package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"tenant/internal/agent"
	"tenant/internal/eval"
	"tenant/internal/model"
	"tenant/internal/plugins/mcpremote"
)

// The fixture world of the tool-loop eval subset (TEN-684): a connector, a
// folder of files and the data behind both. Everything is fixed, so every run
// asks the same questions of the same answers, and nothing in it writes.

type tlItem struct {
	SKU, Name, Supplier string
	Cents, Reorder      int
}

type tlSupplier struct{ ID, Name, Country, Email string }

type tlLine struct {
	SKU string `json:"sku"`
	Qty int    `json:"qty"`
}

var (
	tlCities = []string{"Oslo", "Bergen", "Lyon", "Porto", "Gdansk", "Leeds", "Tampere", "Graz", "Ghent", "Bilbao", "Turin", "Aarhus"}
	tlItems  = []tlItem{
		{"SKU-ANVIL", "Anvil, 50 kg", "S1", 18900, 40},
		{"SKU-GASKET", "Gasket set", "S2", 450, 500},
		{"SKU-HINGE", "Steel hinge", "S3", 225, 300},
		{"SKU-LADDER", "Folding ladder", "S1", 7400, 30},
		{"SKU-ROPE", "Rope, 20 m", "S4", 1840, 120},
		{"SKU-VALVE", "Brass valve", "S2", 1275, 200},
	}
	tlSuppliers = []tlSupplier{
		{"S1", "Fjord Tools", "Norway", "sales@fjord-tools.example"},
		{"S2", "Rhine Seals", "Germany", "orders@rhine-seals.example"},
		{"S3", "Tagus Hardware", "Portugal", "hello@tagus-hw.example"},
		{"S4", "Nordkap Cordage", "Norway", "trade@nordkap.example"},
	}
	tlOrders = map[string][]tlLine{
		"O-1001": {{"SKU-ROPE", 3}, {"SKU-HINGE", 10}},
		"O-1002": {{"SKU-ANVIL", 2}, {"SKU-HINGE", 40}, {"SKU-VALVE", 6}},
	}
	// Each chain escalates from one ticket to the next; the last entry is the
	// resolution code of the ticket before it.
	tlTickets = [][]string{
		{"T-100", "T-104", "T-111", "T-123", "T-130", "T-137", "T-142", "T-150", "T-158", "FROSTBYTE-7"},
		{"T-200", "T-203", "T-207", "T-209", "T-214", "T-216", "T-219", "T-221", "KELP-42"},
	}
	tlUsers   = []string{"kpatel", "amoreau", "jli", "snakamura", "obrien", "fsilva", "mweber", "tnguyen", "ekarlsson", "rdubois", "hsato", "lrossi"}
	tlActions = []string{"sign_in_ok", "sign_in_ok", "sign_in_ok", "file_read", "file_read", "settings_view", "sign_in_failed"}
	tlRegions = []string{"North", "South", "East", "West", "Central"}
	tlTrail   = []string{"start", "fern", "quartz", "birch", "tundra", "sable", "opal", "cedar", "harbor"}
	tlReceipt = []int{2340, 1299, 875, 4410, 650, 3125, 1980, 799, 5200, 1515} // cents
)

const tlAuditDay = "2026-11-03"

// tlPick is a fixed pseudo-random choice in [0,k) for entry n: a hash, not
// math/rand, so the data cannot move with a Go release.
func tlPick(n, salt, k int) int {
	x := uint64(n*7919+salt+1) * 0x9E3779B97F4A7C15
	x ^= x >> 29
	return int(x % uint64(k))
}

// tlStock is how many of item i warehouse w (both from 0) holds.
func tlStock(w, i int) int { return (w*37 + i*53 + 11) % 61 }

// tlAudit is the audit log of tlAuditDay: 2,400 entries, one every 36 seconds.
func tlAudit() []string {
	out := make([]string, 0, 2400)
	for n := range 2400 {
		s := n * 36
		out = append(out, fmt.Sprintf("%02d:%02d:%02d %s %s", s/3600, s/60%60, s%60,
			tlUsers[tlPick(n, 1, len(tlUsers))], tlActions[tlPick(n, 2, len(tlActions))]))
	}
	return out
}

// tlSales is sales.csv: 3,000 rows, Central the region with the most sold.
func tlSales() string {
	var b strings.Builder
	b.WriteString("date,region,product,amount_eur\n")
	for n := range 3000 {
		r := tlPick(n, 3, len(tlRegions))
		cents := 2000 + tlPick(n, 4, 48000)
		if tlRegions[r] == "Central" {
			cents += 4000
		}
		fmt.Fprintf(&b, "2026-%02d-%02d,%s,%s,%d.%02d\n", 1+n%12, 1+n%28, tlRegions[r], tlItems[tlPick(n, 5, len(tlItems))].SKU, cents/100, cents%100)
	}
	return b.String()
}

// tlFiles is the fixture folder, by path under it.
func tlFiles() map[string]string {
	f := map[string]string{
		"notes/release.txt": "Release notes, build 4.12\n\nThis build fixes the stock sync and the audit export.\nCodename: Juniper Falcon\nShips: Thursday\n",
		"sales.csv":         tlSales(),
	}
	for i, name := range tlTrail {
		body := fmt.Sprintf("Trail note %d. Read %s.txt next, in this same folder.\n", i+1, tlTrail[min(i+1, len(tlTrail)-1)])
		if i == len(tlTrail)-1 {
			body = fmt.Sprintf("Trail note %d. This is the end of the trail. The final word is MARIGOLD.\n", i+1)
		}
		f["trail/"+name+".txt"] = body
	}
	for i, c := range tlReceipt {
		f[fmt.Sprintf("receipts/r%02d.txt", i+1)] = fmt.Sprintf("Receipt r%02d\nStore: Hardware Depot\nItems: %d\nTotal: %d.%02d EUR\n", i+1, 1+i%4, c/100, c%100)
	}
	return f
}

// openToolLoopFixtures writes the fixture folder and serves the fixture
// connector in-process, through the same code a local server's tools take.
func openToolLoopFixtures(ctx context.Context) (*mcpremote.Dispatcher, string, func(), error) {
	dir, err := os.MkdirTemp("", "tenant-eval-fixtures-*")
	if err != nil {
		return nil, "", nil, err
	}
	for path, body := range tlFiles() {
		p := filepath.Join(dir, filepath.FromSlash(path))
		if err = os.MkdirAll(filepath.Dir(p), 0o700); err == nil {
			err = os.WriteFile(p, []byte(body), 0o600)
		}
		if err != nil {
			_ = os.RemoveAll(dir)
			return nil, "", nil, err
		}
	}
	srv := tlServer()
	d, closeConn, err := mcpremote.OpenStdio(ctx, mcpremote.StdioConfig{Label: "mcp:eval-fixture",
		Connect: func(ctx context.Context) (io.ReadCloser, io.WriteCloser, error) {
			clientR, serverW := io.Pipe()
			serverR, clientW := io.Pipe()
			go func() { _ = srv.Run(ctx, &mcp.IOTransport{Reader: serverR, Writer: serverW}) }()
			return clientR, clientW, nil
		}}, true, mcpremote.Policy{})
	if err != nil {
		_ = os.RemoveAll(dir)
		return nil, "", nil, err
	}
	return d, dir, func() { closeConn(); _ = os.RemoveAll(dir) }, nil
}

// tlTool adds one read-only fixture tool whose answer is f's value as JSON,
// or as it is when f returns a string.
func tlTool[In any](s *mcp.Server, name, desc string, f func(In) (any, error)) {
	mcp.AddTool(s, &mcp.Tool{Name: "fixture_" + name, Description: desc, Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true}},
		func(_ context.Context, _ *mcp.CallToolRequest, in In) (*mcp.CallToolResult, any, error) {
			v, err := f(in)
			if err != nil {
				return nil, nil, err
			}
			text, ok := v.(string)
			if !ok {
				b, _ := json.Marshal(v)
				text = string(b)
			}
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: text}}}, nil, nil
		})
}

// tlNone is the input of a fixture tool that takes none.
type tlNone struct{}

func tlServer() *mcp.Server {
	s := mcp.NewServer(&mcp.Implementation{Name: "tenant-eval-fixture", Version: "1"}, nil)
	tlStockTools(s)
	tlCatalogueTools(s)
	tlSupportTools(s)
	return s
}

// tlStockTools are the warehouses and what each holds.
func tlStockTools(s *mcp.Server) {
	tlTool(s, "warehouse_list", "Lists the warehouses: id and city.", func(tlNone) (any, error) {
		out := make([]map[string]string, len(tlCities))
		for w, c := range tlCities {
			out[w] = map[string]string{"id": fmt.Sprintf("W%02d", w+1), "city": c}
		}
		return out, nil
	})
	tlTool(s, "warehouse_stock", "The stock one warehouse holds: units of each SKU.", func(in struct {
		WarehouseID string `json:"warehouse_id" jsonschema:"a warehouse id, e.g. W03"`
	}) (any, error) {
		var w int
		if _, err := fmt.Sscanf(in.WarehouseID, "W%d", &w); err != nil || w < 1 || w > len(tlCities) {
			return nil, fmt.Errorf("no warehouse %q", in.WarehouseID)
		}
		stock := make([]tlLine, len(tlItems))
		for i, it := range tlItems {
			stock[i] = tlLine{it.SKU, tlStock(w-1, i)}
		}
		return map[string]any{"warehouse_id": in.WarehouseID, "stock": stock}, nil
	})
}

// tlCatalogueTools are the items and their suppliers.
func tlCatalogueTools(s *mcp.Server) {
	tlTool(s, "item_list", "Lists the catalogue: SKU and name.", func(tlNone) (any, error) {
		out := make([]map[string]string, len(tlItems))
		for i, it := range tlItems {
			out[i] = map[string]string{"sku": it.SKU, "name": it.Name}
		}
		return out, nil
	})
	tlTool(s, "item_info", "One item: name, unit price, supplier id and reorder point.", func(in struct {
		SKU string `json:"sku" jsonschema:"the item's SKU, e.g. SKU-ROPE"`
	}) (any, error) {
		for _, it := range tlItems {
			if it.SKU == in.SKU {
				return map[string]any{"sku": it.SKU, "name": it.Name, "unit_price_eur": fmt.Sprintf("%d.%02d", it.Cents/100, it.Cents%100),
					"supplier_id": it.Supplier, "reorder_point": it.Reorder}, nil
			}
		}
		return nil, fmt.Errorf("no item %q", in.SKU)
	})
	tlTool(s, "supplier_list", "Lists the suppliers: id, name and country.", func(tlNone) (any, error) {
		out := make([]map[string]string, len(tlSuppliers))
		for i, sp := range tlSuppliers {
			out[i] = map[string]string{"id": sp.ID, "name": sp.Name, "country": sp.Country}
		}
		return out, nil
	})
	tlTool(s, "supplier_info", "One supplier: name, country and contact email.", func(in struct {
		SupplierID string `json:"supplier_id" jsonschema:"a supplier id, e.g. S2"`
	}) (any, error) {
		for _, sp := range tlSuppliers {
			if sp.ID == in.SupplierID {
				return map[string]string{"id": sp.ID, "name": sp.Name, "country": sp.Country, "email": sp.Email}, nil
			}
		}
		return nil, fmt.Errorf("no supplier %q", in.SupplierID)
	})
}

// tlSupportTools are the orders, the tickets and the audit log.
func tlSupportTools(s *mcp.Server) {
	tlTool(s, "order_get", "One order: its customer and lines (SKU and quantity).", func(in struct {
		OrderID string `json:"order_id" jsonschema:"an order id, e.g. O-1001"`
	}) (any, error) {
		lines, ok := tlOrders[in.OrderID]
		if !ok {
			return nil, fmt.Errorf("no order %q", in.OrderID)
		}
		return map[string]any{"order_id": in.OrderID, "customer": "C-17", "lines": lines}, nil
	})
	tlTool(s, "ticket_get", "One support ticket: its status, and the ticket it was escalated to or its resolution code.", func(in struct {
		TicketID string `json:"ticket_id" jsonschema:"a ticket id, e.g. T-100"`
	}) (any, error) {
		for _, chain := range tlTickets {
			for i, id := range chain[:len(chain)-1] {
				if id != in.TicketID {
					continue
				}
				if next := chain[i+1]; i+2 < len(chain) {
					return map[string]string{"id": id, "status": "escalated", "escalated_to": next}, nil
				}
				return map[string]string{"id": id, "status": "resolved", "resolution_code": chain[i+1]}, nil
			}
		}
		return nil, fmt.Errorf("no ticket %q", in.TicketID)
	})
	tlTool(s, "audit_log", "The audit log of one day, one entry a line: time, user, action. Give user to see only that user's entries.", func(in struct {
		Day  string `json:"day" jsonschema:"the day, YYYY-MM-DD"`
		User string `json:"user,omitempty" jsonschema:"only this user's entries"`
	}) (any, error) {
		if in.Day != tlAuditDay {
			return "no entries for " + in.Day, nil
		}
		var b strings.Builder
		for _, e := range tlAudit() {
			if in.User == "" || strings.Fields(e)[1] == in.User {
				b.WriteString(e + "\n")
			}
		}
		return b.String(), nil
	})
}

// tlSkills hands a task's injected skills to its agent, as the skills store
// would retrieve them, and serves them to skill_read by name: the eval's
// skills are all trusted (TEN-688).
type tlSkills []agent.SkillCard

func (s tlSkills) RetrieveSkills(context.Context, []float32, int) ([]agent.SkillCard, error) {
	return s, nil
}

func (s tlSkills) Tools() []model.ToolSpec { return []model.ToolSpec{skillReadSpec()} }

func (s tlSkills) Dispatch(_ context.Context, call model.ToolCall) (string, bool, error) {
	name, err := skillReadName(call)
	if err != nil {
		return "invalid arguments: " + err.Error(), true, nil
	}
	for _, c := range s {
		if c.Name == name {
			return skillReadText(c.Name, c.Description, c.Recipe), false, nil
		}
	}
	return fmt.Sprintf("There is no skill named %q.", name), true, nil
}

// taskSkills is a task's injected skills, or nil when it has none.
func taskSkills(t *eval.Task) agent.SkillRetriever {
	if t == nil || len(t.InjectedSkills) == 0 {
		return nil
	}
	cards := make(tlSkills, len(t.InjectedSkills))
	for i, sk := range t.InjectedSkills {
		cards[i] = agent.SkillCard{Name: sk.Name, Description: sk.Description, Recipe: sk.Recipe}
	}
	return cards
}

// toolLoopFixtures is what a tool-loop run adds: the fixture folder, and the
// fixture connector's tools by name. Zero outside the tool-loop subset.
type toolLoopFixtures struct {
	dir   string
	names map[string]bool
}

// withToolLoopFixtures puts the fixture connector over the eval surface for
// the tool-loop subset and closes it with closeTools; other subsets pass
// through. Both fixtures are read-only, so they sit above the restriction.
func withToolLoopFixtures(ctx context.Context, sub eval.Subset, surface evalToolSurface, closeTools func()) (evalToolSurface, toolLoopFixtures, func(), error) {
	if sub != eval.SubsetToolLoop {
		return surface, toolLoopFixtures{}, closeTools, nil
	}
	fx, dir, closeFx, err := openToolLoopFixtures(ctx)
	if err != nil {
		return nil, toolLoopFixtures{}, closeTools, err
	}
	names := map[string]bool{}
	for _, s := range fx.Tools() {
		names[s.Name] = true
	}
	return newEvalOverlay(surface, fx), toolLoopFixtures{dir, names}, func() { closeFx(); closeTools() }, nil
}

// egress approves the agent's sensitive-egress question for a call to one of
// the fixture connector's own tools, and nothing else, as the person a live
// session would ask (TEN-684): its own results passed back to it are not data
// leaving. The overlay shadows those exact names, so a match is the fixture.
// nil outside the tool-loop subset, where the guard refuses as before.
func (f toolLoopFixtures) egress() func(context.Context, string, string) bool {
	if f.dir == "" {
		return nil
	}
	return func(_ context.Context, action, detail string) bool {
		name, _, _ := strings.Cut(detail, " ") // the guard's detail names the called tool first
		return action == "sensitive_egress" && f.names[name]
	}
}
