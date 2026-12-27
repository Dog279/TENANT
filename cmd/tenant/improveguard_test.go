package main

import (
	"context"
	"flag"
	"log/slog"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	croneng "tenant/internal/cron"
	"tenant/internal/improve"
	"tenant/internal/memory/episodic"
	"tenant/internal/memory/skills"
	"tenant/internal/model"
	"tenant/internal/plugins/osys"
)

func agentWideChange(rule string, was ...string) *loopRecord {
	return &loopRecord{Agent: "main", Skills: map[string]string{}, Instructions: was,
		Change: &improve.Change{Instructions: append(slices.Clone(was), rule)}}
}

func TestAJobThatCanDoHarmChangesOnlyWhenAPersonApplies(t *testing.T) {
	ctx := context.Background()
	for name, job := range map[string]croneng.JobDef{
		"makes changes":            {Exec: true},
		"makes changes by default": {UseDefault: []string{croneng.SettingExec}},
		"starts outside":           {Outside: true},
		"leaves the sandbox":       {Permissions: map[string]string{croneng.PermSandbox: croneng.ModeAllow}},
	} {
		t.Run(name, func(t *testing.T) {
			job.ID, job.Improve = "j", croneng.ImproveAllow
			l := newSuggestLab(t, job, croneng.JobDef{ID: "plain", Improve: croneng.ImproveAsk})
			if err := l.m.setPerm("", cronPermExecute, []string{"on"}, surfaceTUI); err != nil {
				t.Fatal(err)
			}
			if err := l.write(ctx, agentWideChange("Cite the source.", "Be brief.")); err != nil {
				t.Fatal(err)
			}
			has := func() string {
				t.Helper()
				set, err := l.m.setups.load("j")
				if err != nil || set == nil || !set.Replaces {
					t.Fatalf("the job has no copy of its own: %+v, %v", set, err)
				}
				sl, err := agentSoul(l.cfgDir, "main")
				if err != nil {
					t.Fatal(err)
				}
				return strings.Join(set.list(sl.Instructions.Items), "|")
			}
			if has() != "Be brief." || l.m.setups.has("plain") {
				t.Errorf("after a change for the agent the job has %q; the plain job was frozen: %v", has(), l.m.setups.has("plain"))
			}
			l.past("j", same("OLD", 10)...)
			l.night()
			rec := l.records()[0]
			if rec.Job != "j" || rec.Outcome != loopWaiting || has() != "Be brief." {
				t.Fatalf("the change did not wait for a person: %+v", rec)
			}
			if got := l.row("j"); got.Improve != croneng.ImproveAsk || !got.AsksFirst {
				t.Errorf("the row says %q", got.Improve)
			}
			if err := l.m.setPerm("j", cronPermImprove, []string{croneng.ImproveAllow}, surfaceTUI); err == nil {
				t.Error("Allow can be chosen")
			}
			if err := l.applyWaiting(ctx, rec.Time); err != nil || has() != "Be brief.|"+loopRule {
				t.Fatalf("applied by a person: %v, has %q", err, has())
			}
			l.prefers("OLD", "clear")
			l.past("j", same("NEW", 10)...)
			l.night()
			if got := l.record(rec.Time); got.Outcome != jobReverted || has() != "Be brief." {
				t.Errorf("%s, has %q", got.line(), has())
			}
		})
	}
}

func TestAWatchedChangeOfSuchAJobOutlivesAChangeForTheAgent(t *testing.T) {
	ctx := context.Background()
	l := newSuggestLab(t, croneng.JobDef{ID: "j", Improve: croneng.ImproveAsk, Outside: true})
	when := l.applied("j", same("OLD", 10))
	if err := l.write(ctx, agentWideChange("Cite the source.", "Be brief.")); err != nil {
		t.Fatal(err)
	}
	system, base := l.turn("j", "base")
	l.wants("the job", system+base, []string{loopRule, newBase}, "Cite the source.")
	l.prefers("OLD", "clear")
	l.past("j", same("NEW", 10)...)
	l.night()
	if rec := l.record(when); rec.Outcome != jobReverted {
		t.Fatalf("%s", rec.line())
	}
	system, base = l.turn("j", "base")
	l.wants("after the revert", system+base, []string{"Be brief.", oldBase}, loopRule, "Cite the source.")
}

func TestWorkRun_TheRealFoldersAreClosedToTheRun(t *testing.T) {
	logs := t.TempDir()
	r := newWorkRig(t, "idle", "--log-dir", logs)
	if _, err := r.run(context.Background(), r.task); err != nil {
		t.Fatal(err)
	}
	work := r.read("pwd")
	fs := flag.NewFlagSet("orchestrate", flag.ContinueOnError)
	c := bindCommon(fs)
	pf := bindPluginFlags(fs)
	if err := fs.Parse(strings.Split(r.read("argv"), "\n")[1:]); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		defaultExecProfiles.Load(nil)
		defaultExecProfiles.SetSecrets(nil)
	})
	loadProfiles(t, map[string]execProfileSetting{"default": {Backend: "container"}})
	defaultExecProfiles.SetSecrets(execSecretRoots(c, pf, nil))
	files := resolveOSRoots(pf, c.cfgDir, c.dataDir, c.logsRoot(), nil)
	commands := osys.Roots{Deny: resolveExecProfile(surfaceLocal, c.cfgDir, c.dataDir, "").Policy.DenyRoots}
	for _, p := range []string{
		filepath.Join(r.c.dataDir, "cron-history.json"), filepath.Join(r.c.dataDir, cronSetupDir, "j.json"), filepath.Join(r.c.dataDir, "x-token.json"),
		filepath.Join(r.c.dataDir, "facts.db"), filepath.Join(r.c.dataDir, ownChecksRoot, "own", "own-w.yaml"), filepath.Join(r.c.dataDir, "eval-artifacts", "loops", "a.json"),
		filepath.Join(r.c.cfgDir, "settings.main.json"), filepath.Join(r.c.cfgDir, "notes.md"), filepath.Join(logs, "tenant.log"),
	} {
		writeTestFile(t, p, "x")
		if files.Check(p, false) == nil || files.Check(p, true) == nil {
			t.Errorf("the file tools open %s", p)
		}
		if commands.Check(p, false) == nil {
			t.Errorf("a confined command opens %s", p)
		}
		if files.Named("cat "+p, "", "the command names it") == nil {
			t.Errorf("a command that names %s is not refused", p)
		}
	}
	if err := files.Check(filepath.Join(work, "outputs", "memo.md"), true); err != nil {
		t.Errorf("the run cannot write its work: %v", err)
	}
	r.c.dataDir = filepath.Join(t.TempDir(), "a,b")
	if _, err := r.argv(workBench{}, r.task); err == nil {
		t.Error("a folder the list cannot name is taken")
	}
}

func TestFileToolGuards_TheAgentCannotRewriteItsRecords(t *testing.T) {
	data := t.TempDir()
	protect, secret := fileToolGuards(t.TempDir(), data, "", &pluginFlags{}, nil)
	r := osys.Roots{Protect: protect, Secret: secret}
	history := cronHistoryPath(data)
	for _, p := range []string{history, filepath.Join(data, "eval-artifacts", "loops", "20261226T010203.000Z.json"), filepath.Join(data, "eval-artifacts", "skill-effects.jsonl")} {
		if r.Check(p, true) == nil {
			t.Errorf("the file tools may write %s", p)
		}
		if read := r.Check(p, false) == nil; read != (p == history) {
			t.Errorf("the file tools may read %s: %v", p, read)
		}
	}
}

type countedEmbedder struct{ asked []string }

func (e *countedEmbedder) Embed(_ context.Context, texts []string) ([][]float32, error) {
	e.asked = append(e.asked, texts...)
	out := make([][]float32, len(texts))
	for i := range out {
		out[i] = []float32{1, 0}
	}
	return out, nil
}

func TestAChatThatRanAnInternalJobIsKeptFromAnExternalModel(t *testing.T) {
	ctx, r := context.Background(), newDraftRig(t)
	cfgDir := t.TempDir()
	lc := &launchConfig{}
	lc.Cron.Jobs = []cronJobConfig{{ID: "in", Spec: "@daily", Prompt: "p"}, {ID: "out", Spec: "@daily", Prompt: "p", Data: croneng.DataExternal}}
	if err := lc.Save(cfgDir); err != nil {
		t.Fatal(err)
	}
	r.withhold = toldByInternalJob(cfgDir)
	inside, outside := model.Profile{ProviderKind: "vllm", Endpoint: "http://10.0.0.1:8000"}, model.Profile{ProviderKind: "openai", Endpoint: "https://api.openai.com"}
	for args, kept := range map[string]bool{`{"id":"in"}`: true, `{"id":"out"}`: false, `{"id":"gone"}`: true, `{"id":`: true} {
		ep := &episodic.Episode{ToolCalls: []episodic.ToolCallRef{{Name: "cron_list"}, {Name: "cron_run_now", Arguments: args}}}
		if got := r.withhold(ep, outside); got != kept {
			t.Errorf("%s: kept from an external model %v, want %v", args, got, kept)
		}
		if args == `{"id":"in"}` && r.withhold(ep, inside) {
			t.Error("kept from a model inside")
		}
	}
	if r.withhold(&episodic.Episode{ToolCalls: []episodic.ToolCallRef{{Name: "cron_list"}}}, outside) {
		t.Error("a turn that ran no job is kept back")
	}
	if _, err := r.episodic.Insert(ctx, &episodic.Episode{AgentID: "main", Prompt: "run my job", Response: "The seal is worn.", SourceRunID: "run-1", EmbedderID: "x", Embedding: []float32{1, 0},
		ToolCalls: []episodic.ToolCallRef{{Name: "cron_run_now", Arguments: `{"id":"in"}`}}}); err != nil {
		t.Fatal(err)
	}
	if err := r.fromRun(ctx, "run-1"); err != nil || len(r.fake.Generated) != 0 || !strings.Contains(r.said.String(), "it holds an internal job's answer") {
		t.Errorf("%v, %d model calls, %s", err, len(r.fake.Generated), r.said)
	}
}

func TestAnInternalJobIsKeptFromAnExternalEmbedder(t *testing.T) {
	ctx := context.Background()
	l := newSuggestLab(t, croneng.JobDef{ID: "j", Improve: croneng.ImproveAsk})
	emb := &countedEmbedder{}
	l.emb, l.embProfile.ProviderKind, l.embProfile.Endpoint = emb, "openai", "https://api.openai.com"
	l.past("j", same("OLD", 10)...)
	if said := l.night(); said != "job j: "+errModelOutside.Error() || len(l.setupLab.llm.Generated) != 0 {
		t.Errorf("%q, %d model calls", said, len(l.setupLab.llm.Generated))
	}
	l.mode("j", cronPermData, croneng.DataExternal)
	l.night()
	when := l.records()[0].Time
	l.mode("j", cronPermData, croneng.DataInternal)
	if err := l.applyWaiting(ctx, when); err == nil || len(emb.asked) != 0 || l.m.setups.has("j") {
		t.Errorf("%v, the embedder was asked for %q", err, emb.asked)
	}
	l.mode("j", cronPermData, croneng.DataExternal)
	if err := l.applyWaiting(ctx, when); err != nil || len(emb.asked) == 0 {
		t.Fatalf("an external job: %v, asked for %q", err, emb.asked)
	}
	l.prefers("NEW", "clear")
	l.past("j", same("NEW", 10)...)
	l.night()
	l.mode("j", cronPermData, croneng.DataInternal)
	emb.asked = nil
	if err := l.widen(ctx, when); err == nil || len(emb.asked) != 0 {
		t.Errorf("widened: %v, asked for %q", err, emb.asked)
	}
	router := func(kind, at string) *model.Router {
		reg := model.NewEmptyRegistry()
		for _, p := range []model.Profile{{ID: "p", Role: model.RolePlanner, Backend: "fake", ProviderKind: "vllm", Endpoint: "http://10.0.0.1", ContextLength: 64000},
			{ID: "e", Role: model.RoleEmbedder, Backend: "fake", ProviderKind: kind, Endpoint: at, EmbedDim: 2, ContextLength: 512}} {
			if err := reg.Add(p); err != nil {
				t.Fatal(err)
			}
		}
		return model.NewRouter(reg, slog.Default())
	}
	c := &commonFlags{agent: "main", cfgDir: l.cfgDir}
	if !improvesOutside(c, router("openai", "https://api.openai.com")) || improvesOutside(c, router("ollama", "http://localhost:11434")) {
		t.Error("the row does not follow the embedder")
	}
	l.embProfile.ProviderKind, l.embProfile.Endpoint = "ollama", "http://localhost:11434"
	if err := l.widen(ctx, when); err != nil {
		t.Errorf("with an embedder inside: %v", err)
	}
	if sk, err := l.st.GetByName(ctx, "main", "state-findings"); err != nil || sk == nil || sk.Status != skills.StatusLive {
		t.Errorf("%+v, %v", sk, err)
	}
}
