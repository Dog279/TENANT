package dashboard

import (
	"strings"
	"testing"
)

func TestPermSeg_NoAskAndUnsetLabel(t *testing.T) {
	s := New(Config{}, nil, nil, nil, nil, nil)
	out, err := s.uiPart("perm-seg", PermSeg{Action: "/cron/permission", Category: "category.exec", Title: "Run commands", NoAsk: true,
		Unset: true, UnsetLabel: "Default: Deny", UnsetSaid: "This job then follows the default, which is Deny now."})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`<div class="seg" role="group" aria-label="Run commands"><details class="confirm-step go"><summary class="btn sm"><span class="c-open">Allow</span>`,
		`<button type="submit" name="mode" value="deny" class="btn sm">Deny</button>`,
		`<button type="button" class="btn sm on" disabled aria-pressed="true">Default: Deny</button>`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("perm-seg without Ask is missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, ">Ask<") || strings.Contains(out, "From this Tenant") {
		t.Errorf("perm-seg without Ask still offers it, or names the fourth state for the fleet:\n%s", out)
	}
	out, _ = s.uiPart("perm-seg", PermSeg{Action: "/cron/permission", Category: "category.exec", Title: "Run commands", Mode: "allow", NoAsk: true,
		Unset: true, UnsetLabel: "Default: Deny", UnsetSaid: "This job then follows the default, which is Deny now."})
	if !strings.Contains(out, `<span class="c-open">Default: Deny</span>`) || !strings.Contains(out, ">Yes, default: Deny</button>") ||
		!strings.Contains(out, `<input type="hidden" name="mode" value="unset">`) {
		t.Errorf("the fourth state under its own name is a confirm step:\n%s", out)
	}
	out, _ = s.uiPart("perm-seg", PermSeg{Action: "/fleet/defaults/permission", Category: "exec", Title: "Run commands", Unset: true})
	if !strings.Contains(out, `aria-pressed="true">From this Tenant</button>`) || !strings.Contains(out, `value="ask" class="btn sm">Ask</button>`) {
		t.Errorf("a control that sets neither field is as it was:\n%s", out)
	}
	out, _ = s.uiPart("perm-seg", PermSeg{Action: "/fleet/defaults/permission", Category: "exec", Title: "Run commands", Mode: "ask", Unset: true})
	if !strings.Contains(out, `<span class="c-open">From this Tenant</span>`) || !strings.Contains(out, `disabled aria-pressed="true">Ask</button>`) {
		t.Errorf("a control that sets neither field and is at Ask is as it was:\n%s", out)
	}
}
