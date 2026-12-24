package store

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"tenant/internal/fsperm"
	"tenant/internal/logs/event"
	"tenant/internal/logs/query"
)

const ftsRows = `SELECT count(*) FROM events_fts_docsize`

func bookFile(t *testing.T, s *Store) string {
	t.Helper()
	path, err := s.file(ctx)
	if err != nil {
		t.Fatal(err)
	}
	return path
}

func fillWords(t *testing.T, s *Store, n int) {
	t.Helper()
	batch := make([]event.Event, n)
	for i := range batch {
		batch[i] = ev("x", strings.Repeat("filler ", 20)+"word"+strconv.Itoa(i))
	}
	if err := s.Commit(ctx, batch); err != nil {
		t.Fatal(err)
	}
}

func damageIndex(t *testing.T, s *Store) {
	t.Helper()
	run(t, s, `DELETE FROM events_fts_data WHERE id = (SELECT max(id) FROM events_fts_data)`)
	if err := s.Check(ctx); !errors.Is(err, ErrIndex) {
		t.Fatalf("Check of a damaged index = %v, want ErrIndex", err)
	}
}

func wantHits(t *testing.T, s *Store, word string, want int64) {
	t.Helper()
	f, err := query.Parse(`"` + word + `"`)
	if err != nil {
		t.Fatal(err)
	}
	if n, err := s.Count(ctx, f); err != nil || n != want {
		t.Errorf("a search for %q finds %d (%v), want %d", word, n, err, want)
	}
}

func wantSoundIndex(t *testing.T, s *Store) {
	t.Helper()
	if err := s.Check(ctx); err != nil {
		t.Errorf("Check = %v", err)
	}
	if mark, err := s.Meta(ctx, rebuildKey); mark != "" || err != nil {
		t.Errorf("the marker is %q (%v), want none", mark, err)
	}
	if got, want := count(t, s, ftsRows), count(t, s, `SELECT count(*) FROM events WHERE msg != ?`, Tombstone); got != want {
		t.Errorf("the index has %d rows for %d events with a text", got, want)
	}
}

func startRebuild(t *testing.T, s *Store, mark string) int64 {
	t.Helper()
	hi, err := s.emptyIndex(ctx, mark)
	if err != nil {
		t.Fatal(err)
	}
	return hi
}

func stepsToEnd(t *testing.T, s *Store, mark string, cur, hi int64) {
	t.Helper()
	for cur < hi {
		next, _, err := s.indexRows(ctx, mark, cur, hi, 10)
		if err != nil {
			t.Fatal(err)
		}
		if next <= cur {
			break
		}
		cur = next
	}
	if err := s.finish(ctx, mark); err != nil {
		t.Fatal(err)
	}
}

func TestCheckNamesADamagedIndex(t *testing.T) {
	path := tempDB(t)
	s := open(t, path, "")
	fillWords(t, s, 3000)
	damageIndex(t, s)
	r, err := Open(path, Options{ReadOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	for name, st := range map[string]*Store{"writable": s, "read-only": r} {
		err := st.Check(ctx)
		if !errors.Is(err, ErrCorrupt) || !errors.Is(err, ErrIndex) || !strings.Contains(err.Error(), "events_fts") {
			t.Errorf("Check on a %s store = %v, want ErrCorrupt and ErrIndex", name, err)
		}
	}

	if !indexOnly([]string{"a events_fts b"}) || indexOnly([]string{"a events_fts b", "Tree 5 page 9: btreeInitPage() returns error code 11"}) {
		t.Error("damage outside the index must not read as index-only")
	}

	sound := open(t, tempDB(t), "")
	const name = "logbook.db.corrupt-20260101-000000-index"
	if err := sound.SetMeta(ctx, rebuildKey, "2026-01-01T00:00:00Z "+name); err != nil {
		t.Fatal(err)
	}
	err = sound.Check(ctx)
	if !errors.Is(err, ErrCorrupt) || !errors.Is(err, ErrIndex) ||
		!strings.Contains(err.Error(), "a rebuild that began 2026-01-01T00:00:00Z is running or did not finish") || strings.Contains(err.Error(), name) {
		t.Errorf("Check with a marker = %v", err)
	}
}

func TestReindexRebuildsTheIndexFromTheEvents(t *testing.T) {
	s := open(t, tempDB(t), "")
	secRecords(t, s, 10)
	fillWords(t, s, 2985)
	const sums = `SELECT count(*) * 1000000000 + sum(length(msg)) FROM events`
	events, before, records := count(t, s, `SELECT count(*) FROM events`), count(t, s, sums), verify(t, s, VerifyOptions{}).Records
	if events != 3000 {
		t.Fatalf("fixture: %d events, want 3000", events)
	}
	damageIndex(t, s)

	res, err := s.Reindex(ctx)
	if err != nil || res.Events != 3000 {
		t.Fatalf("Reindex = %+v, %v", res, err)
	}
	base := filepath.Base(res.Copy)
	stamp, ok := strings.CutSuffix(strings.TrimPrefix(base, "logbook.db.corrupt-"), "-index")
	if !ok || len(stamp) != 15 || filepath.Dir(res.Copy) != filepath.Dir(bookFile(t, s)) {
		t.Errorf("the copy is %s", res.Copy)
	}
	fi, err := os.Stat(res.Copy)
	if err != nil {
		t.Fatal(err)
	}
	if fsperm.Supported() && fi.Mode().Perm() != 0o600 {
		t.Errorf("the copy's mode is %o", fi.Mode().Perm())
	}
	kept, err := Open(res.Copy, Options{ReadOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	defer kept.Close()
	if err := kept.Check(ctx); !errors.Is(err, ErrIndex) || !strings.Contains(err.Error(), "events_fts") {
		t.Errorf("Check of the copy = %v, want the damage as it was", err)
	}
	if n := count(t, kept, sums); n != before {
		t.Errorf("the copy's events sum to %d, want %d", n, before)
	}

	wantSoundIndex(t, s)
	if n := count(t, s, sums); n != before {
		t.Errorf("the events sum to %d after the rebuild, %d before", n, before)
	}
	if v := verify(t, s, VerifyOptions{}); v.Break != nil || v.Records != records {
		t.Errorf("the Security log after the rebuild: %+v, want %d records", v, records)
	}
	if err := s.Commit(ctx, []event.Event{ev("x", "afterwards")}); err != nil {
		t.Fatal(err)
	}
	wantHits(t, s, "word7", 1)
	wantHits(t, s, "afterwards", 1)
}

func TestReindexLeavesForgottenTextOut(t *testing.T) {
	s := open(t, tempDB(t), "")
	if err := s.Commit(ctx, []event.Event{
		inSession(ev(SecurityLog, "approval for "+secretWord), "sess_a", ""),
		ev(SecurityLog, "a kept record"),
		ev("turns", "a kept turn"),
	}); err != nil {
		t.Fatal(err)
	}
	if res, err := s.Forget(ctx, Match{Sessions: map[string]bool{"sess_a": true}}); err != nil || res.Tombstoned != 1 {
		t.Fatalf("Forget = %+v, %v", res, err)
	}
	if res, err := s.Reindex(ctx); err != nil || res.Events != 2 {
		t.Fatalf("Reindex = %+v, %v", res, err)
	}
	wantSoundIndex(t, s)
	wantHits(t, s, secretWord, 0)
	wantHits(t, s, "deleted", 0)
	wantHits(t, s, "kept", 2)
}

func TestReindexKeepsUpWithWritersAndDeletes(t *testing.T) {
	s := open(t, tempDB(t), "")
	var batch []event.Event
	for i := range 40 {
		batch = append(batch, ev("x", "stays"+strconv.Itoa(i)), ev("y", "cleared"+strconv.Itoa(i)))
	}
	batch = append(batch, inSession(ev(SecurityLog, "approval for "+secretWord), "sess_a", ""))
	if err := s.Commit(ctx, batch); err != nil {
		t.Fatal(err)
	}
	const mark = "t logbook.db.corrupt-x-index"
	hi := startRebuild(t, s, mark)
	if err := s.Check(ctx); !errors.Is(err, ErrIndex) || !strings.Contains(err.Error(), "is running or did not finish") {
		t.Errorf("Check during a rebuild = %v", err)
	}
	cur, n, err := s.indexRows(ctx, mark, 0, hi, 10)
	if err != nil || n != 10 {
		t.Fatalf("the first step = %d, %d, %v", cur, n, err)
	}
	if err := s.Commit(ctx, []event.Event{ev("x", "meanwhile")}); err != nil {
		t.Fatal(err)
	}
	if n, err := s.Clear(ctx, "y"); err != nil || n != 40 {
		t.Fatalf("Clear = %d, %v", n, err)
	}
	if res, err := s.Forget(ctx, Match{Sessions: map[string]bool{"sess_a": true}}); err != nil || res.Tombstoned != 1 {
		t.Fatalf("Forget = %+v, %v", res, err)
	}
	stepsToEnd(t, s, mark, cur, hi)
	wantSoundIndex(t, s)
	wantHits(t, s, "meanwhile", 1)
	wantHits(t, s, "stays0", 1)
	wantHits(t, s, "stays39", 1)
	wantHits(t, s, "cleared0", 0)
	wantHits(t, s, "cleared39", 0)
	wantHits(t, s, secretWord, 0)
}

func TestReindexStopsBeforeTheIndexWhenTheCopyFails(t *testing.T) {
	s := open(t, tempDB(t), "")
	fillWords(t, s, 3000)
	damageIndex(t, s)
	before := s.Check(ctx).Error()
	to := bookFile(t, s) + ".corrupt-20260101-000000-index"
	if err := os.WriteFile(to, []byte("in the way"), 0o600); err != nil {
		t.Fatal(err)
	}
	res, err := s.reindexTo(ctx, to)
	if err == nil || !strings.Contains(err.Error(), "is already there") || res.Copy != "" {
		t.Fatalf("reindexTo = %+v, %v", res, err)
	}
	if b, err := os.ReadFile(to); string(b) != "in the way" || err != nil {
		t.Errorf("the file in the way = %q, %v", b, err)
	}
	if err := s.Check(ctx); err == nil || err.Error() != before {
		t.Errorf("Check = %v, want %s", err, before)
	}
	if mark, err := s.Meta(ctx, rebuildKey); mark != "" || err != nil {
		t.Errorf("the marker is %q (%v), want none", mark, err)
	}
}

func TestReindexKeepsNoCopyWhenTheIndexWasNotEmptied(t *testing.T) {
	s := open(t, tempDB(t), "")
	fillWords(t, s, 3000)
	damageIndex(t, s)
	before := s.Check(ctx).Error()
	path := bookFile(t, s)
	run(t, s, `CREATE TRIGGER stop BEFORE INSERT ON meta BEGIN SELECT RAISE(ABORT, 'stopped here'); END`)
	for range 2 {
		res, err := s.Reindex(ctx)
		if err == nil || !strings.Contains(err.Error(), "stopped here") || res != (Reindexed{}) {
			t.Fatalf("Reindex = %+v, %v; want no copy named", res, err)
		}
		if found, _ := filepath.Glob(path + ".corrupt-*"); len(found) != 0 {
			t.Fatalf("the folder holds %v, want no copy", found)
		}
	}
	if err := s.Check(ctx); err == nil || err.Error() != before {
		t.Errorf("Check = %v, want %s", err, before)
	}

	run(t, s, `DROP TRIGGER stop`)
	to := path + ".corrupt-20260101-000000-index"
	if err := s.copyTo(ctx, to); err != nil {
		t.Fatal(err)
	}
	startRebuild(t, s, "2026-01-01T00:00:00Z "+filepath.Base(to))
	run(t, s, `CREATE TRIGGER stop BEFORE INSERT ON meta BEGIN SELECT RAISE(ABORT, 'stopped here'); END`)
	if res, err := s.Reindex(ctx); err == nil || res.Copy != to {
		t.Fatalf("Reindex with a copy from before = %+v, %v; want %s kept", res, err, to)
	}
	if _, err := os.Stat(to); err != nil {
		t.Errorf("the copy from before: %v", err)
	}
}

func TestReindexAfterAStoppedRebuildReusesTheCopy(t *testing.T) {
	s := open(t, tempDB(t), "")
	fillWords(t, s, 3000)
	damageIndex(t, s)
	path := bookFile(t, s)
	to := path + ".corrupt-20260101-000000-index"
	if err := s.copyTo(ctx, to); err != nil {
		t.Fatal(err)
	}
	mark := "2026-01-01T00:00:00Z " + filepath.Base(to)
	hi := startRebuild(t, s, mark)
	if _, _, err := s.indexRows(ctx, mark, 0, hi, 10); err != nil {
		t.Fatal(err)
	}
	res, err := s.Reindex(ctx)
	if err != nil || res.Copy != to || res.Events != 3000 {
		t.Fatalf("Reindex = %+v, %v; want the copy %s", res, err, to)
	}
	if found, _ := filepath.Glob(path + ".corrupt-*"); len(found) != 1 {
		t.Errorf("the folder holds %v, want one copy", found)
	}
	wantSoundIndex(t, s)

	if err := s.SetMeta(ctx, rebuildKey, mark); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(to); err != nil {
		t.Fatal(err)
	}
	res, err = s.Reindex(ctx)
	if err != nil || res.Copy == to || res.Copy == "" {
		t.Fatalf("Reindex with the copy gone = %+v, %v", res, err)
	}
	if _, err := os.Stat(res.Copy); err != nil {
		t.Error(err)
	}
	wantSoundIndex(t, s)
}

func TestReindexTakesANewCopyWhenTheMarkedOneIsNotItsOwn(t *testing.T) {
	s := open(t, tempDB(t), "")
	fillWords(t, s, 3000)
	path := bookFile(t, s)
	dir := filepath.Dir(path)
	good := "logbook.db.corrupt-20260101-000000-index"
	for _, name := range []string{good, "notes-index", "logbook.db.corrupt-20260101-000000"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for name, want := range map[string]string{
		good:                                 filepath.Join(dir, good),
		"notes-index":                        "",
		"logbook.db.corrupt-20260101-000000": "",
		"../logs/" + good:                    "",
		"logbook.db.corrupt-/../" + good:     "",
		"":                                   "",
	} {
		if err := s.SetMeta(ctx, rebuildKey, "t "+name); err != nil {
			t.Fatal(err)
		}
		if got := s.keptCopy(ctx, path); got != want {
			t.Errorf("keptCopy with the marker naming %q = %q, want %q", name, got, want)
		}
	}
	if err := s.SetMeta(ctx, rebuildKey, "t "+good); err != nil {
		t.Fatal(err)
	}
	damageIndex(t, s)
	if got := s.keptCopy(ctx, path); got != "" {
		t.Errorf("keptCopy with new damage = %q, want none", got)
	}
}

func TestReindexStopsWhenAnotherRebuildStarts(t *testing.T) {
	s := open(t, tempDB(t), "")
	fillWords(t, s, 100)
	hi := startRebuild(t, s, "a x")
	cur, _, err := s.indexRows(ctx, "a x", 0, hi, 10)
	if err != nil || cur == 0 {
		t.Fatalf("the first step = %d, %v", cur, err)
	}
	hi = startRebuild(t, s, "b x")
	if _, _, err := s.indexRows(ctx, "a x", cur, hi, 10); !errors.Is(err, errTakenOver) {
		t.Errorf("a step of the first rebuild = %v, want errTakenOver", err)
	}
	if n := count(t, s, ftsRows); n != 0 {
		t.Errorf("the first rebuild put %d rows in the second one's index", n)
	}
	if err := s.finish(ctx, "a x"); !errors.Is(err, errTakenOver) {
		t.Errorf("finish of the first rebuild = %v, want errTakenOver", err)
	}
	if mark, _ := s.Meta(ctx, rebuildKey); mark != "b x" {
		t.Errorf("the marker is %q, want the second rebuild's", mark)
	}
	stepsToEnd(t, s, "b x", 0, hi)
	wantSoundIndex(t, s)
}

func TestReindexOfAnEmptyStore(t *testing.T) {
	s := open(t, tempDB(t), "")
	if res, err := s.Reindex(ctx); err != nil || res.Events != 0 || res.Copy == "" {
		t.Fatalf("Reindex = %+v, %v", res, err)
	}
	wantSoundIndex(t, s)
}

func TestCheckReadsTheIndexAsItIsNow(t *testing.T) {
	s := open(t, tempDB(t), "")
	for round := range 64 {
		fillWords(t, s, 40)
		if err := s.Check(ctx); err != nil {
			t.Fatalf("Check of a sound store after commit %d = %v", round+1, err)
		}
	}
}
