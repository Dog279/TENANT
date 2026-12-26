package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"tenant/internal/memory/episodic"
	"tenant/internal/model"
)

func TestDashChecks_AcceptAndDismissMoveTheFile(t *testing.T) {
	dataDir := t.TempDir()
	d := dashEval{checks: &ownChecks{drafter: checkDrafter{dataDir: dataDir}}}
	writeOwnCheck(t, dataDir, checksProposed, "own-1")
	writeOwnCheck(t, dataDir, checksProposed, "own-2")
	writeOwnCheck(t, dataDir, checksOwn, "own-0")
	if err := os.WriteFile(filepath.Join(checksDir(dataDir, checksProposed), "broken.yaml"), []byte("id: ["), 0o600); err != nil {
		t.Fatal(err)
	}
	rows := d.OwnChecks().Checks
	if len(rows) != 4 || rows[0].ID != "own-2" || rows[1].ID != "own-1" || rows[3].ID != "own-0" || !rows[3].Live || rows[0].Live || len(rows[0].Points) != 2 {
		t.Fatalf("rows = %+v", rows)
	}
	if why := rows[2].Broken; !strings.Contains(why, filepath.Join(checksProposed, "broken.yaml")) || strings.Contains(why, dataDir) {
		t.Errorf("the broken file says %q", why)
	}
	in := func(id, want string) {
		t.Helper()
		if folder, err := draftedIn(dataDir, id); err != nil || folder != want {
			t.Errorf("%s is in %q (%v), want %q", id, folder, err, want)
		}
	}
	if err := d.AcceptCheck("own-1"); err != nil {
		t.Fatal(err)
	}
	in("own-1", checksOwn)
	for _, id := range []string{"own-1", "own-2"} {
		if err := d.DismissCheck(id); err != nil {
			t.Fatal(err)
		}
		in(id, checksDismissed)
	}
	for _, id := range []string{"", "own-9", "own-0", "../own/own-0", "broken"} {
		if d.AcceptCheck(id) == nil {
			t.Errorf("accepting %q should be refused", id)
		}
	}
	in("own-0", checksOwn)
}

func TestDashChecks_AbsentWithoutAControl(t *testing.T) {
	d := dashEval{}
	if _, err := d.DraftChecks(); err == nil || d.OwnChecks() != nil || d.AcceptCheck("own-a") == nil {
		t.Fatal("a Tenant without the control should show no card and refuse")
	}
}

func TestDashChecks_DraftRunsOnceAtATime(t *testing.T) {
	r := newDraftRig(t)
	r.turn(t, "why does the pump leak", "r1", episodic.FeedbackAck)
	r.turn(t, "do the same for the other pump", "r2", episodic.FeedbackAck)
	release := make(chan struct{})
	answer := r.fake.GenerateFn
	r.fake.GenerateFn = func(ctx context.Context, req model.GenerateRequest) (*model.GenerateResponse, error) {
		<-release
		return answer(ctx, req)
	}
	d := dashEval{checks: &ownChecks{drafter: r.checkDrafter, base: context.Background()}}
	done := func() bool { return !d.OwnChecks().Drafting }
	if _, err := d.DraftChecks(); err != nil || done() {
		t.Fatalf("the draft did not start: %v", err)
	}
	if _, err := d.DraftChecks(); err == nil {
		t.Error("a second draft started while one runs")
	}
	close(release)
	eventually(t, "the draft ends", done)
	if v := d.OwnChecks(); v.Drafted != "1 drafted, 1 not drafted" || v.Failed != "" || v.Waiting() != 1 {
		t.Fatalf("view = %+v", v)
	}

	r.turn(t, "why is the hall cold", "r3", episodic.FeedbackAck)
	r.fake.GenerateFn = func(context.Context, model.GenerateRequest) (*model.GenerateResponse, error) {
		return nil, errors.New("the model did not answer")
	}
	if _, err := d.DraftChecks(); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the failed draft ends", done)
	if v := d.OwnChecks(); !strings.Contains(v.Failed, "the model did not answer") || v.Drafted != "" {
		t.Fatalf("view = %+v", v)
	}
}
