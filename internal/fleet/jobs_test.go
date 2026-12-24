package fleet

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"
	"testing"
	"time"

	"tenant/internal/mcp"
)

type jobsRig struct {
	t     *testing.T
	dir   string
	audit *AuditLog
	now   time.Time
	told  []string
	ctx   context.Context
	end   context.CancelFunc
	run   func(ctx context.Context, call string, job JobSpec) JobOutcome
	r     *JobRunner
}

func newJobsRig(t *testing.T) *jobsRig {
	t.Helper()
	dir := t.TempDir()
	if err := SaveChild(ChildPath(dir), gateChild()); err != nil {
		t.Fatal(err)
	}
	return jobsRigIn(t, dir)
}

func jobsRigIn(t *testing.T, dir string) *jobsRig {
	t.Helper()
	j := &jobsRig{t: t, dir: dir, now: time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC)}
	j.audit, _ = openAudit(t, j.dir)
	j.run = func(context.Context, string, JobSpec) JobOutcome { return JobOutcome{End: JobEnded} }
	j.restart()
	t.Cleanup(func() {
		j.end()
		j.r.Wait()
	})
	return j
}

func (j *jobsRig) restart() {
	if j.r != nil {
		j.end()
		j.r.Wait()
	}
	j.ctx, j.end = context.WithCancel(context.Background())
	j.r = newJobRunner(j.ctx, JobRunnerConfig{Dir: j.dir, Audit: j.audit, Now: func() time.Time { return j.now },
		Action: "os_exec", Late: 5 * time.Minute,
		Run:  func(ctx context.Context, call string, job JobSpec) JobOutcome { return j.run(ctx, call, job) },
		Tell: func(warn bool, line string, _ ...any) { j.told = append(j.told, fmt.Sprintf("%v %s", warn, line)) }})
}

func (j *jobsRig) serve(req JobsRequest) (JobsResult, error) {
	j.t.Helper()
	raw, err := j.r.serve(must(json.Marshal(req))(j.t))
	if err != nil {
		return JobsResult{}, err
	}
	var res JobsResult
	if err := json.Unmarshal(raw, &res); err != nil {
		j.t.Fatal(err)
	}
	return res, nil
}

func (j *jobsRig) ask(req JobsRequest) JobsResult {
	j.t.Helper()
	return must(j.serve(req))(j.t)
}

func (j *jobsRig) disk() childJobs {
	j.t.Helper()
	return must(readChildJobs(ChildJobsPath(j.dir)))(j.t)
}

func (j *jobsRig) results(n int) {
	j.t.Helper()
	if err := j.r.ready(); err != nil {
		j.t.Fatal(err)
	}
	for i := range n {
		j.r.st.queue(JobRun{Job: "backup", Started: j.now, End: JobEnded, Exit: i})
	}
	j.r.keep(j.r.st)
}

func (j *jobsRig) records() []AuditRecord {
	j.t.Helper()
	b := must(os.ReadFile(auditFile(j.dir)))(j.t)
	if len(b) == 0 {
		return nil
	}
	var out []AuditRecord
	for _, line := range readLines(j.t, j.dir) {
		out = append(out, must(parseAuditRecord(line))(j.t))
	}
	return out
}

func goodJob() JobSpec {
	return JobSpec{ID: "backup", Spec: "0 4 * * *", TZ: "UTC", Command: "echo ok", Enabled: true, TimeoutS: 60}
}

func TestJobSpecValidate(t *testing.T) {
	for name, c := range map[string]struct {
		edit func(*JobSpec)
		want string
	}{
		"good":                 {func(*JobSpec) {}, ""},
		"the machine's zone":   {func(j *JobSpec) { j.TZ = "" }, ""},
		"every":                {func(j *JobSpec) { j.Spec = "@every 5m" }, ""},
		"longest command":      {func(j *JobSpec) { j.Command = strings.Repeat("x", 8188) }, ""},
		"longest time":         {func(j *JobSpec) { j.TimeoutS = 86400 }, ""},
		"no id":                {func(j *JobSpec) { j.ID = "" }, "a job's id is"},
		"id as a path":         {func(j *JobSpec) { j.ID = "../x" }, "a job's id is"},
		"long id":              {func(j *JobSpec) { j.ID = strings.Repeat("x", 65) }, "a job's id is"},
		"no command":           {func(j *JobSpec) { j.Command = "" }, "1 to 8188 bytes"},
		"long command":         {func(j *JobSpec) { j.Command = strings.Repeat("x", 8189) }, "1 to 8188 bytes"},
		"command not text":     {func(j *JobSpec) { j.Command = "echo \xff" }, "1 to 8188 bytes"},
		"command with a NUL":   {func(j *JobSpec) { j.Command = "echo \x00" }, "1 to 8188 bytes"},
		"bad schedule":         {func(j *JobSpec) { j.Spec = "61 * * * *" }, "a job's schedule: "},
		"long schedule":        {func(j *JobSpec) { j.Spec = strings.Repeat("0,", 252) + "0 * * * *" }, "a job's schedule: longer than 512"},
		"unknown zone":         {func(j *JobSpec) { j.TZ = "Nowhere/Town" }, "a job's time zone: "},
		"zone out of its tree": {func(j *JobSpec) { j.TZ = "../../etc/localtime" }, "a job's time zone: "},
		"long zone":            {func(j *JobSpec) { j.TZ = strings.Repeat("x", 65) }, "a job's time zone: longer than 64"},
		"no time":              {func(j *JobSpec) { j.TimeoutS = 0 }, "a job's time limit"},
		"over a day":           {func(j *JobSpec) { j.TimeoutS = 86401 }, "a job's time limit"},
	} {
		t.Run(name, func(t *testing.T) {
			j := goodJob()
			c.edit(&j)
			err := j.Validate()
			if c.want == "" && err != nil || c.want != "" && (err == nil || !strings.HasPrefix(err.Error(), "fleet: ") || !strings.Contains(err.Error(), c.want)) {
				t.Errorf("Validate = %v, want %q", err, c.want)
			}
		})
	}
}

func TestJobsRequestIsChecked(t *testing.T) {
	many := func(n int) (out []JobSpec) {
		for i := range n {
			j := goodJob()
			j.ID = fmt.Sprintf("j%d", i)
			out = append(out, j)
		}
		return out
	}
	bad := goodJob()
	bad.Command = ""
	for name, req := range map[string]JobsRequest{
		"bad epoch":     {Epoch: "ABC"},
		"17 jobs":       {Jobs: many(17)},
		"twice":         {Jobs: []JobSpec{goodJob(), goodJob()}},
		"a bad job":     {Jobs: []JobSpec{goodJob(), bad}},
		"17 to run now": {Run: strings.Split(strings.Repeat("a ", 16)+"a", " ")},
		"a bad run id":  {Run: []string{"a b"}},
	} {
		t.Run(name, func(t *testing.T) {
			j := newJobsRig(t)
			if _, err := j.serve(req); code(err) != mcp.ErrInvalidParams || !strings.Contains(err.Error(), "fleet/jobs needs a list of at most 16 jobs") {
				t.Errorf("serve = %v", err)
			}
			if _, err := os.Lstat(ChildJobsPath(j.dir)); !errors.Is(err, fs.ErrNotExist) {
				t.Errorf("a refused request left a file: %v", err)
			}
		})
	}
	j := newJobsRig(t)
	if _, err := j.r.serve([]byte(`{"jobs":[]}` + strings.Repeat(" ", maxJobsBytes))); code(err) != mcp.ErrInvalidParams || !strings.Contains(err.Error(), "more than a machine takes") {
		t.Errorf("a huge request: %v", err)
	}
	if _, err := j.r.serve([]byte(`{`)); code(err) != mcp.ErrInvalidParams {
		t.Errorf("no JSON: %v", err)
	}
	if res := j.ask(JobsRequest{Jobs: many(16)}); len(res.Jobs) != 16 {
		t.Errorf("sixteen jobs: %+v", res)
	}
}

func TestJobsSetIsAuditedThenSaved(t *testing.T) {
	j := newJobsRig(t)
	j.ask(JobsRequest{})
	if _, err := os.Lstat(ChildJobsPath(j.dir)); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("a machine that was given no job has a file: %v", err)
	}
	other := goodJob()
	other.ID, other.Enabled = "other", false
	set := []JobSpec{goodJob(), other}
	res := j.ask(JobsRequest{Jobs: set})
	if want := time.Date(2030, 1, 2, 4, 0, 0, 0, time.UTC); len(res.Jobs) != 2 || !res.Jobs[0].Next.Equal(want) || !res.Jobs[1].Next.IsZero() {
		t.Errorf("the answer's jobs = %+v, want the first next at %v and the disabled one at no time", res.Jobs, want)
	}
	recs := j.records()
	said := must(encode(set))(t)
	if len(recs) != 2 || recs[0].Event != AuditCall || recs[1].Event != AuditDone || recs[0].Tool != "fleet/jobs" || recs[1].Tool != "fleet/jobs" ||
		recs[0].Call != recs[1].Call || !strings.HasPrefix(recs[0].Call, "jobs-") || recs[0].Args != string(said) || recs[0].ArgsSHA256 != sum256(said) ||
		recs[1].Outcome != AuditOK || recs[1].Note != "2 added, 0 changed, 0 removed" {
		t.Fatalf("audit = %+v", recs)
	}
	if d := j.disk(); len(d.Jobs) != 2 || d.Epoch != res.Epoch || d.Master != gateFingerprint {
		t.Errorf("the file = %+v", d)
	}

	given := j.now
	j.now = j.now.Add(30 * time.Minute)
	j.ask(JobsRequest{Jobs: []JobSpec{other, goodJob()}})
	if n := len(j.records()); n != 2 {
		t.Errorf("the same set in another order made %d records, want the 2 there were", n)
	}
	changed := goodJob()
	changed.Command = "echo two"
	res = j.ask(JobsRequest{Jobs: []JobSpec{changed}})
	if recs = j.records(); len(recs) != 4 || recs[3].Note != "0 added, 1 changed, 1 removed" {
		t.Fatalf("audit = %+v", recs)
	}
	if at := j.disk().Jobs[0].Cursor; !at.Equal(given) {
		t.Errorf("a new command made the schedule start from %v, want it kept from %v", at, given)
	}
	changed.Spec = "30 * * * *"
	if res = j.ask(JobsRequest{Jobs: []JobSpec{changed}}); !res.Jobs[0].Next.Equal(time.Date(2030, 1, 2, 4, 30, 0, 0, time.UTC)) {
		t.Errorf("a new schedule's next run is %v, want the first from now", res.Jobs[0].Next)
	}

	epoch := res.Epoch
	j.restart()
	if res = j.ask(JobsRequest{Jobs: []JobSpec{changed}}); res.Epoch != epoch || len(j.records()) != 6 {
		t.Errorf("after a restart the epoch is %s (was %s) with %d records, want the same set and 6", res.Epoch, epoch, len(j.records()))
	}
	if _, err := VerifyAudit(j.dir); err != nil {
		t.Error(err)
	}
}

func TestJobsSetIsRefusedWhenTheAuditCannotBeWritten(t *testing.T) {
	j := newJobsRig(t)
	if err := j.audit.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := j.serve(JobsRequest{Jobs: []JobSpec{goodJob()}}); code(err) != codeUnavailable || !strings.Contains(err.Error(), "could not write its audit record, so it did not take the jobs") {
		t.Fatalf("serve = %v", err)
	}
	if _, err := os.Lstat(ChildJobsPath(j.dir)); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the jobs were saved: %v", err)
	}
	if res := j.ask(JobsRequest{}); len(res.Jobs) != 0 {
		t.Errorf("the jobs were taken: %+v", res.Jobs)
	}
}

func TestJobsSetIsRefusedWhenItCannotBeSaved(t *testing.T) {
	j := newJobsRig(t)
	if err := os.Mkdir(ChildJobsPath(j.dir), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := j.serve(JobsRequest{Jobs: []JobSpec{goodJob()}}); code(err) != codeUnavailable || !strings.Contains(err.Error(), "could not save its jobs") {
		t.Fatalf("serve = %v", err)
	}
	if recs := j.records(); len(recs) != 2 || recs[1].Outcome != AuditError || recs[1].Note == "" {
		t.Errorf("audit = %+v, want a call that ended in an error", recs)
	}
	if res := j.ask(JobsRequest{}); len(res.Jobs) != 0 {
		t.Errorf("the jobs were taken: %+v", res.Jobs)
	}
}

func TestJobsAckDropsWhatTheMasterHas(t *testing.T) {
	j := newJobsRig(t)
	j.results(3)
	first := j.ask(JobsRequest{})
	if len(first.Runs) != 3 || first.Runs[0].Seq != 1 || first.More {
		t.Fatalf("the first answer = %+v", first)
	}
	if res := j.ask(JobsRequest{Epoch: newCallID(), Ack: 3}); len(res.Runs) != 3 || res.Epoch != first.Epoch {
		t.Fatalf("an ack of another epoch left %+v", res)
	}
	if res := j.ask(JobsRequest{Ack: 3}); len(res.Runs) != 3 {
		t.Fatalf("an ack of no epoch left %+v", res)
	}
	if res := j.ask(JobsRequest{Epoch: first.Epoch, Ack: 2}); len(res.Runs) != 1 || res.Runs[0].Seq != 3 {
		t.Fatalf("after the ack of 2: %+v", res)
	}
	j.restart()
	if res := j.ask(JobsRequest{Epoch: first.Epoch, Ack: 2}); len(res.Runs) != 1 || res.Runs[0].Seq != 3 || res.Epoch != first.Epoch {
		t.Fatalf("after a restart: %+v", res)
	}
	if res := j.ask(JobsRequest{Epoch: first.Epoch, Ack: 3}); len(res.Runs) != 0 || res.Epoch != first.Epoch {
		t.Fatalf("after the ack of all: %+v", res)
	}
	if d := j.disk(); len(d.Runs) != 0 || d.Seq != 3 {
		t.Errorf("the file = %+v, want no result and the number kept", d)
	}
}

func TestJobsAckAheadStartsANewEpoch(t *testing.T) {
	j := newJobsRig(t)
	j.results(3)
	old := j.ask(JobsRequest{})
	j.ask(JobsRequest{Epoch: old.Epoch, Ack: 1})
	res := j.ask(JobsRequest{Epoch: old.Epoch, Ack: 9})
	if res.Epoch == old.Epoch || !validEpoch(res.Epoch) || len(res.Runs) != 2 || res.Runs[0].Seq != 1 || res.Runs[1].Seq != 2 || res.Runs[0].Exit != 1 {
		t.Fatalf("the answer = %+v, want both results numbered anew under a new epoch", res)
	}
	if d := j.disk(); d.Epoch != res.Epoch || d.Seq != 2 {
		t.Errorf("the file = %+v", d)
	}
}

func TestJobsFileOfAnotherMasterIsNotUsed(t *testing.T) {
	j := newJobsRig(t)
	j.ask(JobsRequest{Jobs: []JobSpec{goodJob()}})
	j.results(1)
	old := j.ask(JobsRequest{Jobs: []JobSpec{goodJob()}})
	c := gateChild()
	c.MasterFingerprint = strings.Repeat("cd", 48)
	if err := SaveChild(ChildPath(j.dir), c); err != nil {
		t.Fatal(err)
	}
	j.restart()
	if res := j.ask(JobsRequest{}); len(res.Jobs) != 0 || len(res.Runs) != 0 || res.Epoch == old.Epoch {
		t.Errorf("the new master was given %+v", res)
	}
}

func TestJobsFileThatDoesNotReadStartsOver(t *testing.T) {
	good := childJobs{Version: 1, Master: gateFingerprint, Epoch: strings.Repeat("a", 32), Seq: 2, Runs: []JobRun{{Seq: 1}, {Seq: 2}}}
	edited := func(fn func(*childJobs)) string {
		s := good.clone()
		fn(s)
		b, _ := json.Marshal(s)
		return string(b)
	}
	for name, text := range map[string]string{
		"garbage":              "{",
		"another version":      edited(func(s *childJobs) { s.Version = 2 }),
		"no epoch":             edited(func(s *childJobs) { s.Epoch = "" }),
		"results out of order": edited(func(s *childJobs) { s.Runs[1].Seq = 1 }),
		"a result ahead":       edited(func(s *childJobs) { s.Seq = 1 }),
		"too large":            strings.Repeat(" ", maxChildJobsBytes) + edited(func(*childJobs) {}),
	} {
		t.Run(name, func(t *testing.T) {
			j := newJobsRig(t)
			writeRaw(t, ChildJobsPath(j.dir), []byte(text))
			res := j.ask(JobsRequest{})
			if len(res.Runs) != 0 || res.Epoch == good.Epoch || !validEpoch(res.Epoch) {
				t.Errorf("the answer = %+v", res)
			}
			if len(j.told) != 1 || j.told[0] != "true fleet child: the record of scheduled jobs does not read; a new one is started" {
				t.Errorf("told %q", j.told)
			}
		})
	}
	j := newJobsRig(t)
	writeRaw(t, ChildJobsPath(j.dir), []byte(edited(func(*childJobs) {})))
	if res := j.ask(JobsRequest{}); len(res.Runs) != 2 || res.Epoch != good.Epoch || len(j.told) != 0 {
		t.Errorf("a good file gave %+v, told %q", res, j.told)
	}
}

func TestJobsFileIsMendedWhenItIsRead(t *testing.T) {
	j := newJobsRig(t)
	cut, bad, idle := childJob{JobSpec: goodJob(), Started: j.now, Due: j.now, Manual: true}, childJob{JobSpec: goodJob()}, childJob{JobSpec: goodJob()}
	bad.ID, bad.Command, idle.ID = "bad", "", "idle"
	s := childJobs{Version: 1, Master: gateFingerprint, Epoch: strings.Repeat("a", 32), Jobs: []childJob{cut, bad, idle, idle}}
	writeRaw(t, ChildJobsPath(j.dir), must(json.Marshal(s))(t))
	for range 2 {
		res := j.ask(JobsRequest{Jobs: []JobSpec{goodJob(), idle.JobSpec}})
		if len(res.Runs) != 1 || res.Runs[0].End != JobStopped || res.Runs[0].Job != "backup" || !res.Runs[0].Manual || !res.Runs[0].Started.Equal(j.now) {
			t.Fatalf("the run the last process did not end gave %+v", res.Runs)
		}
		if len(res.Jobs) != 2 || res.Jobs[0].Running || len(j.records()) != 0 {
			t.Fatalf("jobs = %+v with %d records, want the two good ones, neither running", res.Jobs, len(j.records()))
		}
		j.restart()
	}
}

func TestJobsWaitForChildJSON(t *testing.T) {
	j := newJobsRig(t)
	j.ask(JobsRequest{Jobs: []JobSpec{goodJob()}})
	j.results(1)
	b := must(os.ReadFile(ChildPath(j.dir)))(t)
	writeRaw(t, ChildPath(j.dir), []byte("{"))
	j.restart()
	if _, err := j.serve(JobsRequest{}); code(err) != codeUnavailable {
		t.Fatalf("serve with a child.json that does not read = %v", err)
	}
	writeRaw(t, ChildPath(j.dir), b)
	if res := j.ask(JobsRequest{Jobs: []JobSpec{goodJob()}}); len(res.Runs) != 1 {
		t.Errorf("the result was lost: %+v", res)
	}
}

func TestJobsQueueIsBounded(t *testing.T) {
	j := newJobsRig(t)
	j.results(maxJobResults + 1)
	res := j.ask(JobsRequest{})
	if res.Lost != 1 || res.Runs[0].Seq != 2 || !res.More {
		t.Errorf("lost %d, first %d, more %v; want one lost and the oldest gone", res.Lost, res.Runs[0].Seq, res.More)
	}
	if d := j.disk(); len(d.Runs) != maxJobResults || d.Lost != 1 {
		t.Errorf("the file holds %d results, lost %d", len(d.Runs), d.Lost)
	}
	j.r.st.queue(JobRun{Job: "backup", Tail: strings.Repeat("é", maxJobTail)})
	if last := j.r.st.Runs[maxJobResults-1]; len(last.Tail) > maxJobTail || !last.Clipped {
		t.Errorf("a tail of %d bytes was kept, clipped %v", len(last.Tail), last.Clipped)
	}
}

func TestJobsAnswerCarriesAtMost32(t *testing.T) {
	j := newJobsRig(t)
	j.results(40)
	res := j.ask(JobsRequest{})
	if len(res.Runs) != 32 || !res.More {
		t.Fatalf("%d results, more %v", len(res.Runs), res.More)
	}
	res = j.ask(JobsRequest{Epoch: res.Epoch, Ack: res.Runs[31].Seq})
	if len(res.Runs) != 8 || res.More || res.Runs[0].Seq != 33 {
		t.Errorf("then %d results from %d, more %v", len(res.Runs), res.Runs[0].Seq, res.More)
	}
}

func TestJobRunCheck(t *testing.T) {
	at := time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC)
	ran := JobRun{Seq: 1, Job: "backup", Started: at, TookMS: 5, End: JobEnded, Exit: 3}
	missed := JobRun{Seq: 1, Job: "backup", Due: at, Last: at, Missed: 2, Why: JobMissedHeld}
	for name, c := range map[string]struct {
		run  JobRun
		edit func(*JobRun)
		ok   bool
	}{
		"a run":               {ran, func(*JobRun) {}, true},
		"a Windows exit code": {ran, func(r *JobRun) { r.Exit = 0xC0000005 }, true},
		"a refused run":       {ran, func(r *JobRun) { r.End = JobRefused }, true},
		"no job":              {ran, func(r *JobRun) { r.Job = "" }, false},
		"no end":              {ran, func(r *JobRun) { r.End = "" }, false},
		"another end":         {ran, func(r *JobRun) { r.End = "fine" }, false},
		"no start":            {ran, func(r *JobRun) { r.Started = time.Time{} }, false},
		"a start too late":    {ran, func(r *JobRun) { r.Started = at.AddDate(200, 0, 0) }, false},
		"took less than none": {ran, func(r *JobRun) { r.TookMS = -1 }, false},
		"took over a month":   {ran, func(r *JobRun) { r.TookMS = 31*86400*1000 + 1 }, false},
		"exit over 32 bits":   {ran, func(r *JobRun) { r.Exit = 1 << 32 }, false},
		"exit under 32 bits":  {ran, func(r *JobRun) { r.Exit = -1<<31 - 1 }, false},
		"missed":              {missed, func(*JobRun) {}, true},
		"missed too many":     {missed, func(r *JobRun) { r.Missed = 1<<20 + 1 }, false},
		"missed under none":   {missed, func(r *JobRun) { r.Missed = -1 }, false},
		"missed for nothing":  {missed, func(r *JobRun) { r.Why = "bored" }, false},
		"missed at no time":   {missed, func(r *JobRun) { r.Due = time.Time{} }, false},
		"missed to no time":   {missed, func(r *JobRun) { r.Last = time.Time{} }, false},
	} {
		c.edit(&c.run)
		if err := c.run.Check(); (err == nil) != c.ok {
			t.Errorf("%s: Check = %v", name, err)
		}
	}
}
