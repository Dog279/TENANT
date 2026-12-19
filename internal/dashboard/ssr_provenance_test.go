package dashboard

import (
	"strings"
	"testing"
	"time"
)

func TestSSR_CompactionProvenance(t *testing.T) {
	s, fm := memServer()

	body := get(t, s, "/memory/provenance").Body.String()
	if !strings.Contains(body, "Nothing has been summarized yet.") {
		t.Errorf("empty provenance should say nothing compacted yet:\n%s", body)
	}

	fm.compProv = &CompactionProvenanceView{
		HasSummary: true,
		Summary:    "## Active Task\nship P4.6",
		MsgCount:   3,
		Origin:     "working",
		After:      time.Unix(1000, 0),
		Before:     time.Unix(2000, 0),
		Events:     []ProvenanceEventView{{When: time.Unix(1000, 0), Role: "user", Content: "the original question"}},
	}
	body = get(t, s, "/memory/provenance").Body.String()
	for _, want := range []string{"ship P4.6", "the original question", "3 messages", "Summaries"} {
		if !strings.Contains(body, want) {
			t.Errorf("provenance page missing %q:\n%s", want, body)
		}
	}
}
