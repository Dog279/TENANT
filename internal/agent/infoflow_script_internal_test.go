package agent

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"tenant/internal/model"
)

func TestInfoFlowOnAScriptThatReadsACSV(t *testing.T) {
	var b strings.Builder
	b.WriteString("date,region,product,amount_eur\n")
	regions := []string{"North", "South", "East", "West", "Central"}
	for n := range 400 {
		fmt.Fprintf(&b, "2026-%02d-%02d,%s,SKU-ANVIL,%d.%02d\n", 1+n%12, 1+n%28, regions[n%5], 20+n, n%100)
	}
	var tr infoFlowTracker
	tr.record([]model.InfoFlowLabel{{Sensitivity: model.SensitivitySensitive, Provenance: model.ProvenanceLocalFile}}, b.String())
	code := func(c string) json.RawMessage {
		raw, _ := json.Marshal(map[string]string{"code": c})
		return raw
	}
	cases := []struct {
		name, code string
		want       bool
	}{
		{"path only", "import csv\nrows = list(csv.reader(open('/tmp/fx/sales.csv')))\nprint(len(rows))", false},
		{"short column names", "import csv\nfor r in csv.DictReader(open('/tmp/fx/sales.csv')):\n    t[r['region']] = r['date']", false},
		{"a long column name", "import csv\nfor r in csv.DictReader(open('/tmp/fx/sales.csv')):\n    t[r['region']] += float(r['amount_eur'])", true},
		{"the header line", "print('date,region,product,amount_eur')", true},
		{"a pasted row", "rows = ['2026-01-01,North,SKU-ANVIL,20.00']", true},
	}
	for _, c := range cases {
		_, matched := tr.match(code(c.code))
		t.Logf("%-20s matched=%v", c.name, matched)
		if matched != c.want {
			t.Errorf("%s: matched %v, want %v", c.name, matched, c.want)
		}
	}
}
