package fleet

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"tenant/internal/mcp"
)

const (
	anEpoch      = "0123456789abcdef0123456789abcdef"
	anotherEpoch = "fedcba9876543210fedcba9876543210"
)

func (r *rig) jobsKid(t *testing.T, name string) (*kid, *jobsRig) {
	t.Helper()
	k := r.kid(t, name, StateConfirmed)
	j := jobsRigIn(t, k.dir)
	r.serveJobs(t, k, j)
	return k, j
}

func (r *rig) serveJobs(t *testing.T, k *kid, j *jobsRig) {
	t.Helper()
	k.jobs = j.r
	k.client()
	k.start()
	k.awaitDisk(LinkConnected)
	r.awaitOnline(t, k.mach.ID, true)
}

func (r *rig) jobs(t *testing.T, id string, req JobsRequest) (JobsResult, error) {
	t.Helper()
	return r.mgr.Jobs(memCtx(t, waitLong), id, req)
}

func (k *kid) cutLink() {
	k.mu.Lock()
	k.pulled = make(chan struct{})
	k.mu.Unlock()
	k.kill()
}

func jobRuns(n int, tail string) string {
	runs := make([]string, n)
	for i := range runs {
		runs[i] = fmt.Sprintf(`{"seq":%d,"job":"backup","started":"2030-01-02T04:00:00Z","end":"exit","tail":%q}`, i+1, tail)
	}
	return `{"epoch":"` + anEpoch + `","runs":[` + strings.Join(runs, ",") + `]}`
}

func jobStates(n int) string {
	states := make([]string, n)
	for i := range states {
		states[i] = fmt.Sprintf(`{"id":"job%d"}`, i)
	}
	return `{"epoch":"` + anEpoch + `","jobs":[` + strings.Join(states, ",") + `]}`
}

func TestJobsTravelOverTheLink(t *testing.T) {
	r := newRig(t)
	k, j := r.jobsKid(t, "web1")
	j.run = func(_ context.Context, _ string, job JobSpec) JobOutcome {
		return JobOutcome{End: JobEnded, Exit: 3, Tail: "ran " + job.Command}
	}
	job := hourly()
	res := must(r.jobs(t, k.mach.ID, JobsRequest{Jobs: []JobSpec{job}}))(t)
	if !validEpoch(res.Epoch) || len(res.Runs) != 0 || len(res.Jobs) != 1 || res.Jobs[0].ID != job.ID || !res.Jobs[0].Next.Equal(clock(4, 0)) {
		t.Fatalf("the set was answered with %+v", res)
	}
	if d := j.disk(); len(d.Jobs) != 1 || d.Jobs[0].JobSpec != job {
		t.Fatalf("the machine holds %+v", d.Jobs)
	}
	must(r.jobs(t, k.mach.ID, JobsRequest{Epoch: res.Epoch, Jobs: []JobSpec{job}, Run: []string{job.ID}}))(t)
	j.r.work.Wait()
	res = must(r.jobs(t, k.mach.ID, JobsRequest{Epoch: res.Epoch, Jobs: []JobSpec{job}}))(t)
	if len(res.Runs) != 1 || res.Runs[0].Check() != nil || !res.Runs[0].Manual || res.Runs[0].Exit != 3 || res.Runs[0].Tail != "ran echo ok" {
		t.Fatalf("the run now gave %+v", res.Runs)
	}
	res = must(r.jobs(t, k.mach.ID, JobsRequest{Epoch: res.Epoch, Ack: 1}))(t)
	if len(res.Runs)+len(res.Jobs) != 0 || len(j.disk().Jobs) != 0 {
		t.Errorf("after an empty set and an ack: %+v", res)
	}
	r.echo(t, k.mach.ID)
}

func TestJobResultsSurviveALostLink(t *testing.T) {
	r := newRig(t)
	k, j := r.jobsKid(t, "web1")
	ran := 0
	j.run = func(context.Context, string, JobSpec) JobOutcome {
		ran++
		return JobOutcome{End: JobEnded, Exit: ran}
	}
	job := goodJob()
	job.Spec = "* * * * *"
	req := JobsRequest{Jobs: []JobSpec{job}}
	req.Epoch = must(r.jobs(t, k.mach.ID, req))(t).Epoch

	k.cutLink()
	k.awaitDisk(LinkOffline)
	r.awaitOnline(t, k.mach.ID, false)
	if _, err := r.jobs(t, k.mach.ID, req); !errors.Is(err, ErrOffline) {
		t.Fatalf("asked with the link down: %v, want ErrOffline", err)
	}
	const due = jobResultsPerAsk + 3
	for i := range due {
		j.at(3, 5+i)
		j.tick()
	}
	k.restore()
	k.awaitDisk(LinkConnected)
	r.awaitOnline(t, k.mach.ID, true)

	first := must(r.jobs(t, k.mach.ID, req))(t)
	if again := must(r.jobs(t, k.mach.ID, req))(t); !reflect.DeepEqual(again, first) {
		t.Errorf("an answer that was lost comes back different: %+v, then %+v", first, again)
	}
	if len(first.Runs) != jobResultsPerAsk || !first.More {
		t.Fatalf("the first answer has %d results, more %v", len(first.Runs), first.More)
	}
	req.Ack = first.Runs[len(first.Runs)-1].Seq
	second := must(r.jobs(t, k.mach.ID, req))(t)
	got := append(first.Runs, second.Runs...)
	if len(got) != due || second.More || second.Lost != 0 {
		t.Fatalf("%d results of %d, more %v, lost %d", len(got), due, second.More, second.Lost)
	}
	for i, run := range got {
		if run.Seq != uint64(i)+1 || run.Exit != i+1 || !run.Due.Equal(clock(3, 5+i)) || run.Check() != nil {
			t.Errorf("result %d is %+v", i, run)
		}
	}
	req.Ack = uint64(due)
	if third := must(r.jobs(t, k.mach.ID, req))(t); len(third.Runs) != 0 {
		t.Errorf("sent again after the ack: %+v", third.Runs)
	}
	k.stop()
	r.awaitOnline(t, k.mach.ID, false)
	j.restart()
	r.serveJobs(t, k, j)
	if after := must(r.jobs(t, k.mach.ID, req))(t); len(after.Runs) != 0 || after.Epoch != req.Epoch || ran != due {
		t.Errorf("after a restart: %+v, and %d runs of %d", after, ran, due)
	}
}

func TestAnOlderChildHasNoJobs(t *testing.T) {
	r := newRig(t)
	k := r.up(t, "old")
	if _, err := r.jobs(t, k.mach.ID, JobsRequest{Jobs: []JobSpec{goodJob()}}); !errors.Is(err, ErrNoJobs) {
		t.Fatalf("an older child: %v, want ErrNoJobs", err)
	}
	r.echo(t, k.mach.ID)
}

func TestJobsNeedLinkVersionsThatGoTogether(t *testing.T) {
	r := newRig(t)
	k := r.kid(t, "newer", StateConfirmed)
	j := jobsRigIn(t, k.dir)
	k.jobs = j.r
	k.client()
	k.c.linkVersion = 3
	k.start()
	k.await(LinkConnected)
	r.awaitOnline(t, k.mach.ID, true)
	_, err := r.jobs(t, k.mach.ID, JobsRequest{Jobs: []JobSpec{goodJob()}})
	if !errors.Is(err, ErrIncompatible) || errors.Is(err, ErrNoJobs) {
		t.Fatalf("a machine two versions ahead: %v, want ErrIncompatible", err)
	}
	if j.r.st != nil {
		t.Errorf("it took the jobs: %+v", j.r.st)
	}
}

func TestHostileJobAnswersAreRefused(t *testing.T) {
	h := newHostile(t)
	var answer atomic.Pointer[string]
	id := h.liar(t, "liar", func(c *rawChild, msg mcp.Message) bool {
		if msg.Method != methodJobs {
			return false
		}
		c.reply(msg, *answer.Load())
		return true
	})
	first := h.link(t, id)
	ask := func(raw string) (JobsResult, error) {
		answer.Store(&raw)
		return h.jobs(t, id, JobsRequest{Epoch: anEpoch, Ack: 4})
	}
	for name, tc := range map[string]struct{ raw, why string }{
		"too large":             {`{"epoch":"` + anEpoch + `","pad":"` + strings.Repeat("x", maxJobsBytes) + `"}`, "more than a master reads"},
		"a list":                {`[]`, "what cannot be read: "},
		"a time with a page":    {`{"epoch":"` + anEpoch + `","jobs":[{"id":"a","next":"` + strings.Repeat("y", 100_000) + `"}]}`, "what cannot be read: "},
		"nothing":               {`null`, "an epoch that is not one"},
		"an epoch in capitals":  {`{"epoch":"` + strings.ToUpper(anEpoch) + `"}`, "an epoch that is not one"},
		"33 results":            {jobRuns(jobResultsPerAsk+1, ""), "more results than one answer carries"},
		"a result numbered 0":   {`{"epoch":"` + anotherEpoch + `","runs":[{"seq":0}]}`, "results out of order"},
		"a number twice":        {`{"epoch":"` + anEpoch + `","runs":[{"seq":5},{"seq":5}]}`, "results out of order"},
		"numbers that go down":  {`{"epoch":"` + anEpoch + `","runs":[{"seq":6},{"seq":5}]}`, "results out of order"},
		"a result acknowledged": {`{"epoch":"` + anEpoch + `","runs":[{"seq":4},{"seq":5}]}`, "a result the master already has"},
		"17 jobs":               {jobStates(MaxMachineJobs + 1), "more jobs than a machine holds"},
		"a job id with a path":  {`{"epoch":"` + anEpoch + `","jobs":[{"id":"../a"}]}`, "a job whose id is not valid or is there twice"},
		"a job twice":           {`{"epoch":"` + anEpoch + `","jobs":[{"id":"a"},{"id":"a"}]}`, "a job whose id is not valid or is there twice"},
	} {
		res, err := ask(tc.raw)
		if want := "fleet: machine " + id + " answered fleet/jobs with " + tc.why; err == nil || !strings.HasPrefix(err.Error(), want) {
			t.Errorf("%s: %.300v, want %s", name, err, want)
		} else if len(err.Error()) > 1000 {
			t.Errorf("%s: an error of %d bytes", name, len(err.Error()))
		}
		if !reflect.DeepEqual(res, JobsResult{}) {
			t.Errorf("%s: refused, and returned %+v", name, res)
		}
	}
	if res, err := ask(jobStates(MaxMachineJobs)); err != nil || len(res.Jobs) != MaxMachineJobs {
		t.Errorf("16 jobs: %+v, %v", res, err)
	}
	long := strings.Replace(jobRuns(jobResultsPerAsk, strings.Repeat("é", maxJobTail)), anEpoch, anotherEpoch, 1)
	res, err := ask(long)
	if err != nil || len(res.Runs) != jobResultsPerAsk {
		t.Fatalf("32 results of a new epoch: %d, %v", len(res.Runs), err)
	}
	for _, run := range res.Runs {
		if len(run.Tail) != maxJobTail || !run.Clipped {
			t.Fatalf("a tail of %d bytes, clipped %v", len(run.Tail), run.Clipped)
		}
	}
	if h.link(t, id) != first || !h.status(t, id).Online {
		t.Error("the link did not stay up")
	}
	h.intact(t)
}

func TestMasterChecksJobsBeforeSending(t *testing.T) {
	r := newRig(t)
	var asked atomic.Int64
	id := r.liar(t, "web1", func(c *rawChild, msg mcp.Message) bool {
		if msg.Method != methodJobs {
			return false
		}
		asked.Add(1)
		c.reply(msg, jobStates(0))
		return true
	})
	noCommand := goodJob()
	noCommand.Command = ""
	for name, req := range map[string]JobsRequest{
		"a job with no command": {Jobs: []JobSpec{noCommand}},
		"a job twice":           {Jobs: []JobSpec{goodJob(), goodJob()}},
		"17 jobs":               {Jobs: make([]JobSpec, MaxMachineJobs+1)},
		"a bad epoch":           {Epoch: "x"},
		"a bad id to run":       {Run: []string{"a b"}},
	} {
		if _, err := r.jobs(t, id, req); err == nil || !strings.HasPrefix(err.Error(), "fleet: not a list of jobs a machine takes: ") {
			t.Errorf("%s: %v", name, err)
		}
	}
	if n := asked.Load(); n != 0 {
		t.Errorf("%d bad requests were sent", n)
	}
	if _, err := r.jobs(t, id, JobsRequest{Jobs: []JobSpec{goodJob()}}); err != nil || asked.Load() != 1 {
		t.Errorf("a good request: %v, sent %d times", err, asked.Load())
	}
	if _, err := r.jobs(t, "m0000000000000000", JobsRequest{}); !errors.Is(err, ErrUnknown) {
		t.Errorf("a machine that is not there: %v", err)
	}
}

func TestJobsWireShapeNeverChanges(t *testing.T) {
	at := clock(4, 0)
	req := JobsRequest{Epoch: anEpoch, Ack: 2, Jobs: []JobSpec{goodJob()}, Run: []string{"backup"}}
	res := JobsResult{Epoch: anEpoch, More: true, Lost: 1, Jobs: []JobState{{ID: "backup", Next: at, Running: true}}, Runs: []JobRun{
		{Seq: 3, Job: "backup", Due: at, Started: at, TookMS: 5, End: JobEnded, Exit: 3, Tail: "x", Clipped: true, Manual: true},
		{Seq: 4, Job: "backup", Due: at, Missed: 2, Last: at, Why: JobMissedDown}}}
	for got, want := range map[string]string{
		string(must(encode(req))(t)): `{"epoch":"` + anEpoch + `","ack":2,"jobs":[{"id":"backup","spec":"0 4 * * *","tz":"UTC","command":"echo ok","enabled":true,"timeout_s":60}],"run":["backup"]}`,
		string(must(encode(res))(t)): `{"epoch":"` + anEpoch + `","runs":[{"seq":3,"job":"backup","due":"2030-01-02T04:00:00Z","started":"2030-01-02T04:00:00Z","took_ms":5,"end":"exit","exit":3,"tail":"x","clipped":true,"manual":true},` +
			`{"seq":4,"job":"backup","due":"2030-01-02T04:00:00Z","missed":2,"last":"2030-01-02T04:00:00Z","why":"down"}],"more":true,"lost":1,"jobs":[{"id":"backup","next":"2030-01-02T04:00:00Z","running":true}]}`,
	} {
		if got != want {
			t.Errorf("wire form\n%s\nwant\n%s", got, want)
		}
	}
	back, err := parseJobsResult([]byte(`{"later":1,`+string(must(encode(res))(t))[1:]), req)
	if err != nil || !reflect.DeepEqual(back, res) {
		t.Errorf("with a key from a later version: %+v, %v", back, err)
	}
}

func FuzzParseJobsResult(f *testing.F) {
	for _, seed := range []string{
		jobRuns(1, "x"), jobRuns(jobResultsPerAsk, "x"), jobRuns(jobResultsPerAsk+1, "x"), jobRuns(1, strings.Repeat("é", maxJobTail)),
		jobStates(1), jobStates(MaxMachineJobs), jobStates(MaxMachineJobs + 1),
		`{"epoch":"` + anotherEpoch + `","runs":[{"seq":1}],"later":1}`,
		`{"epoch":"` + anEpoch + `","runs":[{"seq":18446744073709551615},{"seq":1}]}`,
		`{"epoch":"` + anEpoch + `","jobs":[{"id":"a"},{"id":"a"}]}`,
		`{"epoch":"x"}`, `[]`, `null`, ``, `{`,
	} {
		f.Add([]byte(seed), uint64(0))
		f.Add([]byte(seed), uint64(1))
	}
	f.Fuzz(func(t *testing.T, raw []byte, ack uint64) {
		res, err := parseJobsResult(raw, JobsRequest{Epoch: anEpoch, Ack: ack})
		if err != nil {
			if !reflect.DeepEqual(res, JobsResult{}) {
				t.Fatalf("refused and returned %+v", res)
			}
			return
		}
		if !validEpoch(res.Epoch) || len(res.Runs) > jobResultsPerAsk || len(res.Jobs) > MaxMachineJobs {
			t.Fatalf("accepted %d results and %d jobs of epoch %q", len(res.Runs), len(res.Jobs), res.Epoch)
		}
		last := uint64(0)
		if res.Epoch == anEpoch {
			last = ack
		}
		for _, run := range res.Runs {
			if run.Seq <= last || len(run.Tail) > maxJobTail {
				t.Fatalf("accepted result %d after %d with a tail of %d bytes", run.Seq, last, len(run.Tail))
			}
			last = run.Seq
		}
		seen := map[string]bool{}
		for _, j := range res.Jobs {
			if !validCallID(j.ID) || seen[j.ID] {
				t.Fatalf("accepted the job id %q", j.ID)
			}
			seen[j.ID] = true
		}
	})
}

func FuzzJobsServe(f *testing.F) {
	good, _ := json.Marshal(goodJob())
	for _, seed := range []string{
		`{"jobs":[` + string(good) + `]}`,
		`{"jobs":[` + string(good) + `,` + string(good) + `]}`,
		`{"jobs":[` + string(good) + `],"run":["backup","other"]}`,
		`{"epoch":"` + anEpoch + `","ack":2,"jobs":[` + string(good) + `]}`,
		`{"epoch":"` + anEpoch + `","ack":18446744073709551615}`,
		`{"epoch":"` + anotherEpoch + `","ack":3}`,
		`{"jobs":[{"id":"a","spec":"@every 1ns","command":"x","enabled":true,"timeout_s":1}]}`,
		`{"jobs":[{"id":"a","spec":"* * * * *","tz":"../../etc/passwd","command":"x","timeout_s":1}]}`,
		`{"ack":-1}`, `{}`, `[]`, `null`, ``, `{`,
	} {
		f.Add([]byte(seed))
	}
	f.Fuzz(func(t *testing.T, params []byte) {
		j := newJobsRig(t)
		if err := j.r.ready(); err != nil {
			t.Fatal(err)
		}
		j.r.st.Epoch = anEpoch
		j.results(3)
		before := j.disk()
		raw, err := j.r.serve(params)
		j.r.work.Wait()
		after := j.disk()
		if err != nil {
			if !reflect.DeepEqual(after, before) {
				t.Fatalf("refused (%v) and changed %+v to %+v", err, before, after)
			}
			return
		}
		var req JobsRequest
		if err := json.Unmarshal(params, &req); err != nil {
			t.Fatalf("took what cannot be read: %v", err)
		}
		if _, err := parseJobsResult(raw, req); err != nil {
			t.Fatalf("a master refuses the answer: %v: %s", err, raw)
		}
		if len(after.Jobs) != len(req.Jobs) || len(after.Jobs) > MaxMachineJobs {
			t.Fatalf("holds %d jobs of %d", len(after.Jobs), len(req.Jobs))
		}
		for i, held := range after.Jobs {
			if held.Validate() != nil || held.JobSpec != req.Jobs[i] {
				t.Fatalf("holds %+v, was given %+v", held.JobSpec, req.Jobs[i])
			}
		}
		if req.Epoch != anEpoch && len(after.Runs) < len(before.Runs) {
			t.Fatalf("dropped results on the word of another epoch: %+v", after.Runs)
		}
	})
}

func TestJobsAskEndsWithItsContext(t *testing.T) {
	r := newRig(t)
	id := r.liar(t, "web1", func(_ *rawChild, msg mcp.Message) bool { return msg.Method == methodJobs })
	if _, err := r.mgr.Jobs(memCtx(t, 100*time.Millisecond), id, JobsRequest{}); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("a machine that does not answer: %v", err)
	}
}
