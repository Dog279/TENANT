package dashboard

import (
	"net/url"
	"strings"
	"testing"
)

type nextRequest struct{ *fakeQueue }

func (q nextRequest) Decide(id, decision string) error {
	err := q.fakeQueue.Decide(id, decision)
	q.add(PendingApproval{ID: "ap-next", Category: "exec", Action: "os_exec", Detail: "ls", Origin: "local"})
	return err
}

func TestApprovalCardShowsTheRequestsNote(t *testing.T) {
	fq := &fakeQueue{}
	fq.add(PendingApproval{ID: "ap-dir", Category: "exec", Action: "os_exec", Detail: "make", Note: "In the folder /srv/<b>app", Origin: "local"},
		PendingApproval{ID: "ap-bare", Category: "exec", Action: "os_exec", Detail: "make", Origin: "local"})
	page := get(t, safetyServer(&fakeSafety{perms: safetyPerms()}, fq, SafetyFacts{}), "/safety").Body.String()
	if got := item(t, page, "ap-dir"); !strings.Contains(got, `<pre class="q-detail">make</pre>`) || !strings.Contains(got, "In the folder /srv/&lt;b&gt;app</div>") {
		t.Errorf("the card lacks its note:\n%s", got)
	}
	if got := item(t, page, "ap-bare"); strings.Contains(got, "q-note") {
		t.Errorf("a request with no note draws an empty one:\n%s", got)
	}
}

func TestAnAnswerLeavesNoNoteUnderTheNextRequest(t *testing.T) {
	for next, want := range map[bool]bool{false: true, true: false} {
		fq := &fakeQueue{}
		fq.add(PendingApproval{ID: "ap-1", Category: "exec", Action: "os_exec", Detail: "ls", Origin: "local"},
			PendingApproval{ID: "ap-2", Category: "exec", Action: "os_exec", Detail: "ls", Origin: "local"})
		s := safetyServer(&fakeSafety{perms: safetyPerms()}, fq, SafetyFacts{})
		if next {
			s.SetApprovals(nextRequest{fq})
		}
		q := url.Values{"decision": {"deny"}}
		body := safetyPost(t, s, "/safety/approvals/ap-1?"+q.Encode(), nil, true).Body.String()
		if got := strings.Contains(body, "Your agent was told no."); got != want {
			t.Errorf("a new request arrived %v: the note is shown %v\n%s", next, got, body)
		}
	}
}
