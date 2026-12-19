package agent

import (
	"path/filepath"
	"testing"

	"tenant/internal/logs"
)

func TestApprovalLinesKeepTheApprovalsFolderForOneRelease(t *testing.T) {
	root := t.TempDir()
	h, err := logs.Open(root, logs.Options{})
	if err != nil {
		t.Fatal(err)
	}
	for _, ev := range []Event{
		{Kind: EventApproval, Text: "os_exec: rm -rf build"},
		{Kind: EventApprovalPending, Approval: &ApprovalEvent{ID: "ap-1", Category: "exec", Action: "os_exec"}},
		{Kind: EventApprovalResolved, Approval: &ApprovalEvent{ID: "ap-1", Category: "exec", Action: "os_exec", Outcome: "approved"}},
	} {
		e, ok := EntryFor(ev)
		if !ok || e.Source != "approvals" {
			t.Fatalf("%s files under %q, want approvals", ev.Kind, e.Source)
		}
		h.Log(e)
	}
	if err := h.Close(); err != nil {
		t.Fatal(err)
	}
	if files, _ := filepath.Glob(filepath.Join(root, "approvals", "*.log")); len(files) != 1 {
		t.Fatalf("the approvals folder holds %v", files)
	}
}
