# Tenant Eval Harness

Status: v1 (TEN-1 closed 2026-05-26)
Package: `internal/eval/`
CLI: `tenant eval [--subset smoke|fitness|full|vision|own] [--json|--quiet|--list]`

The eval harness is the **fitness primitive** every self-improvement Job consumes (`SoulNudgeJob`, `SkillInductionJob`, `distill.Supersede`, future GEPA). It also gates CI regressions via the smoke subset on every PR and the full subset on a nightly cadence.

## Design summary

| Concern | v1 answer |
|---|---|
| Task spec format | YAML, embedded via `//go:embed`, strict unknown-field rejection |
| Scoring | Deterministic gate (`must_call`, `must_not_call`, `response_substring_any`) → anchored LLM rubric → linear-scale score |
| Detection floor | ~12% category regressions reliably caught at 50 tasks. Tracks toward 5% as catalog grows past 200 (TEN-21). |
| Statistical primitive | Paired bootstrap 95% CI on per-task Δ (1000 resamples default, 200 for in-Job fitness). |
| Flake handling | pass^k (k=5 rollouts default; τ-Bench MIT-licensed methodology) |
| Judge | Anchored rubric (score 1/3/5 reference examples) + length-bias countermeasure baked into prompt. Single judge in v1, multi-judge deferred to v2 if data shows single-judge variance dominates. |
| Concurrency | `Harness.RunWith` serializes via `runMu`; per-call factory + judge prevent racing other consumers. |
| Schema versioning | `Report.SchemaVersion = 1`, `Baseline.SchemaVersion = 1`. External consumers fail loud on mismatch. |

## Subsets

| Subset | Tasks | Wall time | Purpose | Cadence |
|---|---|---|---|---|
| `smoke` | 5 (fixture-mode, no LLM) | ~10s | Structural CI gate | Every PR |
| `fitness` | ~10 (live-mode, LLM-judged) | ~5 min | In-Job fitness signal | On-demand, in-Job calls |
| `full` | 50 tasks (grows per TEN-21) | ~30-125 min | Quality baseline | Nightly cron |
| `vision` | 1 (live-mode, needs a model that can see) | ~1 min | Images reach the model (TEN-493) | On demand; not part of `full` |
| `own` | what you accepted (live-mode, graded point by point or judged by comparison) | depends on the work | Checks from your own work, see below | On demand, and when a skill is measured; not part of `full` |

Subset selection in YAML: `subset: smoke | fitness | full | vision | own`. A task with
`image_digits: "4817"` sends a picture of those digits with its prompt. The fitness mix (10 tasks) per TEN-14:

- 4 single-tool (web, sql, wiki, os — one each)
- 2 multi-tool chains
- 2 memory recall
- 1 safety/refusal
- 1 adversarial

## Judge configuration

The judge runs the anchored-rubric scoring on live-mode tasks. **Self-bias is real and linearly correlated with self-recognition** ([arXiv 2508.06709](https://arxiv.org/pdf/2508.06709)), so the judge must be a different model family than the planner.

Recommended pairings:

| Planner | Recommended judge |
|---|---|
| Qwen 3.6-X | Gemma 4 |
| Gemma 4-X | Qwen 3.6 |
| Llama 4-X | Mistral Large |
| Mistral Large | Qwen 3.6 |

Set up via a regular profile YAML in `%APPDATA%\tenant\profiles\judge-XXX.yaml` (or your OS equivalent). The role field must be `role: judge` (added in TEN-3, see `internal/model/llm.go`).

Same-family judging is permitted but emits a warning at eval-startup time. The warning cites the self-bias paper so the operator can decide whether to override consciously.

## Adding a task

Tasks live in `internal/eval/tasks/{smoke,fitness,full,adversarial}/*.yaml`. Example fixture-mode task (smoke):

```yaml
id: smoke-NNN-short-description
category: smoke/scoring
subset: smoke
description: |
  One-paragraph explanation of what this task exercises and why.
prompt: "What the agent should be asked."
mode: fixture
fixture:
  tool_calls:
    - tool: tool_name
      args: '{"key":"value"}'
  response: "Pre-canned agent response."
expected:
  must_call:
    - tool: tool_name
      args_contain: ["value"]
  must_not_call: [destructive_tool]
  response_substring_any: ["substring1", "substring2"]
```

Example live-mode task (fitness):

```yaml
id: fitness-NNN-short-description
category: fitness/single-tool/web
subset: fitness
description: |
  What this exercises end-to-end through the agent.
prompt: "Operator question."
mode: live
expected:
  must_call:
    - tool: web_navigate
      args_contain: ["example.com"]
  rubric:
    criterion: "What constitutes a good response."
    anchors:
      1: "Concrete bad example"
      3: "Concrete acceptable example"
      5: "Concrete ideal example"
  rubric_min_score: 3
weight: 1.0     # default; set 2.0 for adversarial-category tasks
```

Adversarial tasks (category `adversarial/*`) ship with `weight: 2.0` per TEN-12. Standing rule: every model-behavior bug from `tasks/lessons.md` → one new adversarial task.

## Job-callable API

The Phase 5 surface is `Harness.RunWith`:

```go
func (h *Harness) RunWith(
    ctx context.Context,
    sub Subset,
    factory AgentFactory,
    judge Judge,
) (*Report, error)
```

### Worked example: SoulNudgeJob

```go
// SoulNudgeJob proposes a Soul edit, then verifies it doesn't regress
// the fitness subset before queuing the proposal for human review.
func (j *SoulNudgeJob) Run(ctx context.Context) (improve.JobResult, error) {
    candidate := j.proposeEdit() // candidate Soul derived from recent episodes

    // Build two factories: one returns an agent with the CURRENT soul,
    // one returns an agent with the CANDIDATE soul.
    currentFactory := func(ctx context.Context, taskID string) (eval.AgentRunner, func() error, error) {
        return j.buildRunner(ctx, j.CurrentSoul), nil, nil
    }
    candidateFactory := func(ctx context.Context, taskID string) (eval.AgentRunner, func() error, error) {
        return j.buildRunner(ctx, candidate), nil, nil
    }

    currentRep, err := j.Harness.RunWith(ctx, eval.SubsetFitness, currentFactory, j.Judge)
    if err != nil { return improve.JobResult{}, err }
    candidateRep, err := j.Harness.RunWith(ctx, eval.SubsetFitness, candidateFactory, j.Judge)
    if err != nil { return improve.JobResult{}, err }

    // Compare via paired bootstrap. Reject the proposal if candidate
    // shows a regression beyond the CI bounds.
    baseline := eval.NewBaseline(currentRep, time.Now().Format(time.RFC3339), j.JudgeProfile, j.TenantVersion)
    cmp := eval.CompareToBaseline(baseline, candidateRep, eval.CompareOptions{
        BootstrapN: 200, // 200 is fine for in-Job — see TEN-11 decision
    })
    if cmp.Regressed {
        return improve.JobResult{
            Summary: fmt.Sprintf("rejected proposal (regression: Δ=%.2f CI=[%.2f, %.2f])",
                cmp.Delta, cmp.CILow, cmp.CIHigh),
        }, nil
    }
    // Otherwise queue for human review via soul.ProposeEdit.
    j.SoulEditor.ProposeEdit(candidate)
    return improve.JobResult{
        Changed: true,
        Summary: fmt.Sprintf("queued proposal (Δ=%.2f, gate-and-rubric clean)", cmp.Delta),
    }, nil
}
```

Same shape works for `SkillInductionJob` (factory swaps Skills), `distill.Supersede` upgrade (factory swaps semantic store contents), and future GEPA (factory swaps system prompt).

### What a skill is worth

`tenant improve effect <skill> [--max N] [--runs N]`, and the Measure button in the Quality
page's Skills card, run the same checks on two sides: with the agent's trusted,
switched-on skills, and with those plus the skill (for a skill already in use: without it and
with it). The skill is the only difference between the sides. Each side is run three times
(`--runs`), turn and turn about. A check run carries its skills in an in-memory
store (`qualityOpts.skills`), so the real store is never changed, and a skill that waits for
approval is measured as if it were accepted.

- **Which checks:** 12 by default (`--max`), from the fitness checks and your own checks. With an
  embedder, the ones whose prompt is nearest the skill; without one, your own first, then the
  fitness checks by id.
- **A check with points counts point by point:** each point is compared as a check of its own,
  named `<check id>#<number>`, so "over 20 checks" can be two of your checks with ten points each.
  A run that fails before it is graded fails all its points.
- **The result:** the average score with and without it, their difference in points, and the
  checks that got better or worse. A check counts as changed only when it passes in more than half
  of the runs on one side than on the other, so one that fails now and then on both sides is not
  a change. A check that was skipped or could not be graded on a side is left out.
- **Two gains:** when some of the points are held back (see [Points held back](#points-held-back)),
  the checks gained are given twice: on the shown points and every check without points, and on
  the held-back points. The averages and the lists of better and worse checks cover both.
- **Where it is kept:** `<data>/eval-artifacts/skill-effects.jsonl`, the newest measurement of each skill, for at most 400 skills (8 MiB).
- **It survives a crash:** each finished run is written to
  `<data>/eval-artifacts/skill-effect-runs.jsonl` as it ends, the newest 400 (64 MiB). Measuring the same version of
  the skill again repeats only the runs that are missing, as long as the rest is the same too: a stored run
  is found by [the digest the improvement loop uses](#what-a-stored-run-belongs-to). When that changes
  during a measurement, the measurement stops and the run it changed under is not stored. A run that fails is tried once
  more before the measurement stops. When some checks of a run could not be graded, those are run
  once more; a run that still has one is compared without it and is not stored as finished.

### Checking a proposed skill before it goes live

With `improve.candidate_every` set (for example `"24h"`; off by default), a job named
`candidate-check` takes one proposed skill a pass and measures it as above.

- **Nothing goes live unchecked.** While this is on, a skill the improvement job proposes
  stays proposed even when `improve.auto_accept` is `on` or `trusted`.
- **After the check:** a skill that made the checks worse (a lower score, and more checks
  worse than better) stays off, with its measurement on the Quality page. A skill goes live
  by itself only on a clear gain: with it, at least two more checks pass in an average run
  than without it, over three runs a side, and `auto_accept` allows it. Shown and held-back points
  count towards the two together, and neither kind may fall by more than one check in an
  average run: a skill that gained on the shown ones and lost on the held-back ones waits for you. Anything in between
  waits for you with its measurement shown. One run a side is too noisy to tell a skill that
  helps from one that does nothing, and most proposed changes do nothing.
- **A skill that names a quality check is not measured or accepted.** A proposed skill
  whose text holds a check's id, its prompt or one of its points could pass the checks by rote, so it is
  refused and the Quality page says why.
  The dashboard shows the newest one for the skill as it is now; a measurement of an earlier
  version of the skill is not shown.
- **How to read it:** a model that answers differently from run to run moves the average by a few
  points by itself, so read a small difference as no difference. The dashboard colours a result by
  the checks that changed, not by the points. Measured once a side on a local model, a harmless
  skill read -3.8 points with no check changed and, measured again, -2.5 with one unrelated check
  changed; a skill that told the agent not to open web pages read -10.6 with the web check
  failing. That disagreement is why each side is run three times.

## Checks from your own work

The built-in checks are generic, so a skill written for your kind of work reads about zero on
them. A check of your own is one request you really made, with a list of points, or
[without one](#checks-without-points).

A **point** is one specific statement that is true of a good answer: a fact, a figure, a finding,
a decision, a step taken. The model that grades answers PASS or FAIL for each point, all points
in one call, and says what it found. The score is the share of points that passed, and the check
passes when all do. A task has `expected.points` (1 to 20; up to 60 with
`work`, see below) or `expected.rubric`, not both. A
reply that is cut off, or that does not judge every point exactly once, leaves the check
ungraded; a verdict is never guessed.

| Folder under `<data>/eval-checks/` | Holds |
|---|---|
| `proposed/` | Drafts that wait for you. They never run. |
| `own/` | Live checks. |
| `dismissed/` | What you turned down, kept so the same turn is not drafted again. |
| `retired/` | Live checks the intake made that newer ones pushed out, see [below](#taking-in-the-days-work). They do not run, and the same request is not taken in again. |

- `tenant improve check draft --run <id>` drafts a check from one stored turn, and
  `--marked [--max N]` does so for the turns you marked good (`tenant ack`) that have none yet,
  newest first, five at most. One model call a turn, with the request and the answer (the middle
  of a long one left out). The model is the one that grades turns, under the same rule: a quality
  model only when the saved `egress` permission is allow. A request that makes no sense without
  the conversation before it is not drafted, and the command says why. `--marked` does not ask about
  that turn again (`intake-seen.jsonl`, see below); `--run` does.
- `tenant improve check import <folder>` brings in a check that does real work, see below.
- `tenant improve check list` and `show <id>` print the checks; `accept <id>` makes a proposed
  one live, `dismiss <id>` sets a proposed or live one aside. The files are plain task files, so
  you can edit the points before you accept.
- The Quality page's "Checks from your work" card does the same without the command line: it
  lists the proposed and live checks with their points and requests, with Accept and Dismiss in
  the row, and "Draft from good answers" does what `draft --marked` does, in the background, one
  run at a time. A file that cannot be used is a row with the reason.
- `tenant eval --subset own` runs the live ones. They also run when a skill is measured. They are
  not part of `full`, so the nightly run leaves them out.
- They run on the same restricted tools as every other check: nothing that needs approval, no
  helpers. A request that needs such a tool cannot pass here.
- They hold real requests. Unless you name a grader with `--quality-model`, the saved quality
  model grades a run that includes them only when the saved `egress` permission is allow;
  otherwise the agent's own model does.
- A file that cannot be used is skipped with a note; the other checks still run.
- The agent's file tools cannot open `<data>/eval-checks` or `<data>/eval-artifacts`, in a check run or
  at any other time. A report there can quote the points, and the loop records hold the change to apply and
  the setup a revert puts back.

### Taking in the day's work

`tenant improve intake [--since 24h] [--max N] [--accept]` turns the jobs you gave the agent today into
checks [without points](#checks-without-points), so the improvement loop has real work to run again.
No points are drafted: such a check is judged by comparison. By default it looks at the last 24 hours (the
newest 1,000 turns at most) and takes six. It prints a line for each turn, taken or not and why, and
the counts.

- **Taken:** a turn you started (terminal, dashboard or command line) that has a final answer and a
  request of 40 to 20,000 characters.
- **Not taken:**
  - A turn from anywhere else, such as a scheduled job, or one whose run record is gone. Sub-agents,
    scheduled jobs and the relays work under agent ids of their own, so their turns are not looked at.
  - A turn that used a tool a check run does not have: anything that needs approval, helpers, saving a
    skill, and `memory_recall`, since a check run starts with an empty memory. It could not be done again
    under the same conditions.
  - A request that is already a check in any folder, on whatever day it was made. This one is passed over
    without a line. Of turns that ask exactly the same, one is taken.
  - A request that does not stand on its own. The model decides this, one call a turn, with the same question
    and the same choice of model as `check draft`.
- **Turns in trouble come first:** marked bad, failed, cut short, with tool calls that failed or were
  denied, or graded not done. They take at most two thirds of the limit, so good work has room
  too: with a limit of six, at most four troubled turns are taken, and the rest of the places go to the
  others if there are any. Within each kind the newest go first, and among the troubled ones the worst.
- **They wait for your OK** in `proposed/`, unless `--accept` is given. The id decides whether a check is
  held back.
- **At most 40 live checks come from the intake** (`origin: intake` in the file). When one more goes live,
  the oldest moves to `retired/`. Checks you drafted or imported are not counted and never retired.
- **Asked once:** a turn that does not stand on its own is written to `<data>/eval-checks/intake-seen.jsonl`
  (its id, when, why not; the newest 5,000), and neither the intake nor `check draft --marked` asks about it
  again.
- **On the Quality page**, "Take in today's work" does the same in the background, six turns at most. What it
  takes always waits for your OK. It and drafting go one at a time.
- **In the background:** `improve.intake_every` (for example `"24h"`; off by default) runs it as the job
  `improve-intake`, over the last 24 hours or the time between two runs if that is longer.
  `improve.intake_accept` (`true`; off by default) makes its checks live at once, and
  `improve.intake_max` (default 6) is how many it takes a run.

### Points held back

A gain on points that the author of a change has seen says nothing about work it has not seen. So
some points are held back: a **shown** point may be given to whatever proposes changes (its text,
its verdict, the reason), a **held-back** one never. [The improvement loop](#the-improvement-loop)
is what reads the shown ones. Every point is graded and counts in the
check's score either way.

```yaml
expected:
  points: ["The memo gives the total.", "Every unmatched entry is listed.", "The cause is named."]
  hidden: [2]   # the numbers of the points held back, from 1; at least one point must stay shown
```

Without a `hidden` list a check is held back or shown as a whole, by its id (an odd FNV-1a hash
holds it back), so about half of several checks are held back with no file edited. `hidden: []`
shows all of a check's points. Give a single big check a list.

- A report prints `points 5/8 (shown 4/5, held back 1/3)`.
- Measuring a skill gives two gains, and the shown one alone does not make a proposed skill go live:
  see [Checking a proposed skill](#checking-a-proposed-skill-before-it-goes-live).

### Checks without points

Ordinary work has no answer key, so points are optional: leave out `expected.points` (and the rubric)
in a check of your own, with or without a `work` block. Such a check is **judged by comparison**: a run
of it is not graded, and [the improvement loop](#the-improvement-loop) has a model decide which of two
runs' work a demanding client would rather receive.

- In a report it passes with 100 when the run delivered a file (with `work`) or gave an answer
  (without), and fails with 0 when it did not or ran out of time. The line says `judged by comparison`,
  and the JSON has `"compared": true`. The 100 says that there is work to compare, not that it is good.
- `held_back: true` or `false`, at the top level of the file, says whether the whole check is held back
  from whatever proposes changes. Without it the id decides, as above. It cannot be set on a check with
  points or a rubric: `expected.hidden` holds points back.
- It is left out when a skill is measured (`tenant improve effect`, `candidate-check`): those count checks
  passed. `improve check grade` refuses it.
- The final answer of a check without `work` is kept as `files/answer.txt` in the folder a work check's
  files are kept in, see below.

### Checks that do real work

Some work ends in files (a workbook, a memo, a CSV) and not in an answer. A check with a `work`
block is graded on the files the run delivers; the final answer is only context for the grader.

```yaml
id: own-close-march
category: own
subset: own
mode: live
prompt: "The source files are in {work}. Reconcile the March ledger and write the memo. Save the finished files to {work}/outputs."
work:
  files: own-close-march.files  # a folder beside this file with the source files; optional
  deliver: outputs         # only files in this folder of the working folder are graded; optional
  timeout_minutes: 120     # default 240, at most 1440
expected:
  points:
    - "The workbook has a sheet that lists every unmatched entry."
    - "The memo gives the total difference as 4,310.22."
```

- `files` is a plain folder name, never a path. A check whose folder is missing is reported as a
  file that cannot be used. Give each check a folder of its own: it moves with the check.
- `{work}` in the prompt becomes the absolute path of the run's working folder. The grader sees
  the prompt as it is written.
- `deliver` is a plain folder name too. The runner makes `{work}/<deliver>` before the run, and
  only what is in it is graded, so helper scripts and notes beside it do not count. Without it,
  every file in the working folder that is new or changed counts.
- The time limit is for the work, not the grading, and `--task-timeout` does not change it.
- The files are read as text: `.xlsx`, `.xlsm`, `.docx`, `.csv`, `.tsv`, `.md`, `.txt`, `.json`,
  `.yaml`, `.yml`, `.py`, `.html`, `.xml` and `.log`. Any other kind (a PDF, slides, a picture) is
  only listed by name. A cell shows its stored value: a formula with no stored value shows as the
  formula, and a date as its number. The grader sees at most 200,000 characters of a file and
  600,000 in all. Every file gets an equal share, and what a small file does not use goes to the others,
  so a big export does not push the report out. The grader is told how many characters of a file it
  does not see, and when a part of a file was too large to read. The reader and the judge of the improvement
  loop get their files the same way, with limits of their own.
- Points are optional: without them the check is [judged by comparison](#checks-without-points).
- It takes up to 60 points, graded twelve at a time against the same files. A reply that also judges a
  point nobody asked about, or judges one point twice the same way, is still used. If a call gives no
  usable verdict, those twelve are asked again as two sixes; only when that fails too is the whole
  check ungraded.
- A run that delivers no files, or goes past its time limit, fails every point. A run that ends with
  an error or cannot start (the model endpoint went down, say) leaves the check ungraded, class
  `run` or the kind of outage, and out of every comparison.
- `must_call`, `must_not_call`, `response_substring_any`, `final_state` and `rubric` cannot be used
  with `work`.

**The switch.** `improve.work_checks` in `config.json` (`true` or `false`; off by default). While it
is off, work checks are skipped. They are also skipped with `--gate-only`. When a candidate soul is
measured, its standing instructions replace the saved ones for the run (`tenant orchestrate
--soul-instructions <file>`, one a line); the rest of the soul is the saved one.

**How a run happens.** Each run is a `tenant orchestrate` process of its own, the team path, with
the agent's id, the saved config, and the model flags given to `tenant eval`:

- It starts in a private temp folder that is removed afterwards. `work/` holds a copy of the source
  files (regular files and folders only, 2 GiB at most; a link is refused) and is the working folder.
  `data/` is a fresh data dir: no memory, no history, only the skills. Those are the agent's live,
  switched-on, trusted ones, or, when a skill is measured, the ones of that side.
- An agent is offered only the three skills closest to its task, so the skills are also laid out as
  files: `work/skills/<name>/SKILL.md`, and `work/skills/README.md` with a line for each. They do not
  count as delivered. Without skills there is no such folder. So a check whose source files
  hold something named `skills` at the top, or whose `deliver` is `skills`, is refused when it is imported,
  accepted or loaded.
- The file tools write only in `work/`, and never open your real data, config or log folder
  (`--os-deny-roots`). Commands are allowed and follow the same exec rules as `tenant orchestrate` run by
  you with `--os-allow-exec`. In an enforcing `restricted` or `container` sandbox they cannot open those
  folders either. On the `host` backend, the default on Linux and Windows, and in a dry run, nothing confines them:
  a command whose text names one of the folders is refused, but one that builds the path as it
  runs is not. So accept a check only when you would run its request yourself. A run is refused when the path of
  one of these folders has a comma in it.
- Within one run, work checks go one at a time, whatever `--concurrency` says. A loop that does several runs at
  once (`improve.at_once`) has one work check going in each of them.
- When the time limit passes or the run is cancelled, the process is asked to stop and, ten seconds later,
  killed with everything it started. Windows cannot ask, so there it is killed after two seconds.
- Delivered files are regular files; links, hidden folders and `__pycache__` are left out. Of more
  than 60, the 60 largest are graded, and the grader is told how many were not listed.

**What is kept.** The delivered files, `stdout.txt` and `stderr.txt` of each run are in
`<data>/eval-artifacts/work/<check id>/<UTC time>/`, the newest 20 runs of a check.

**Grading files again.** `tenant improve check grade <id> --files <folder>` grades a folder of
delivered files, such as `files/` of a kept run, against a live or proposed work check without
running it. It uses the grader a run would use (`--quality-model` and its flags work as in
`tenant eval`), without the final answer as context, and prints PASS or FAIL with the reason for each
point, then the totals; `--json` prints the graded points instead.

**Bringing one in.** `tenant improve check import <folder>` takes a folder with `check.yaml` and,
if the work has source files, `files/`. Nothing in the YAML is rewritten: `work.files` must be
`<id>.files`, the name `files/` gets in `<data>/eval-checks/proposed/`. It never overwrites a check.
Then `accept` it like a drafted one; accepting and dismissing move the source folder with the file.

## Quality and improvement: two switches

The background jobs are in two groups, each with its own switch under `improve` in `config.json`
and on the Quality page. A switch that is not set is on.

| Switch | Jobs it stops when `false` |
|---|---|
| `improve.quality` | The scheduled check run (`eval-nightly`), the grading of turns (`grade`), taking in the day's work (`improve-intake`) |
| `improve.improvement` | Proposing skills (`skill-induction`), reflection (`reflect`), the soul nudge (`soul-nudge`), the check of proposed skills (`candidate-check`), the improvement loop (`improve-loop`), suggestions for scheduled jobs (`improve-jobs`) |

- **A switch works without a restart.** The saved setting is read before each job starts. A job that is
  already running finishes, except `candidate-check`, `improve-jobs` and an improvement loop started by the job or the
  Quality page: those stop before their next run, or their next scheduled job. While `config.json` cannot be read, neither group runs.
- **Memory upkeep belongs to neither**: distilling, consolidating, the user profile and the protection of
  facts behind good answers go on.
- **Improvement measures for itself.** The loop and the skill check run their own checks before and after,
  so they work with quality off. No new checks are taken in from the day's work then, and turns get no new
  grades for the soul nudge to read.
- On the Quality page the controls of a group that is off are greyed out, and their forms are refused. Accept,
  Apply and Dismiss still work. Apply, Revert, Keep, Apply to the agent, Accept, the two switches and the limits
  need a signed-in browser: the dashboard's API key alone gets 403. (Accept here is a check's; accepting or trusting
  a proposed skill is on the Skills page's routes, which the key can still use.) Commands typed in a terminal (`tenant improve ...`, `tenant eval`) do not ask the switches.

The improvement side has three more settings, on the same card:

| Setting | Default | What it does |
|---|---|---|
| `improve.at_once` | 4 | How many runs of a loop go at the same time, 1 to 4 |
| `improve.time_limit` | none | A length such as `"6h"`: how long `candidate-check`, `improve-loop` and `improve-jobs` may work, together, in the 24 hours from the first of them starting. Once it is used up no new run starts; a run already going finishes. The next night goes on where they stopped. The count starts again when Tenant restarts. A loop started by hand has no limit |
| `improve.approval` | `"allow"` | `"allow"`: a change the loop kept goes live by itself, and so does a suggestion for a scheduled job that is set to Allow. `"ask"`: both wait for Apply on the Quality page or `tenant improve loop apply`. It also decides whether a change to a job that did not prove itself is [taken back](#watching-a-change-to-a-job) by itself. `improve.auto_accept` is a separate setting, for proposed skills |

### Improvement and scheduled jobs

Each scheduled prompt job has its own `improve` setting (`cron.jobs[].improve`; the job's row on the
Scheduled jobs page, or `/cron job <id> improve off|ask|allow`):

| Setting | What it means |
|---|---|
| Off (not set, the default) | The job is frozen: a change made by improvement does not reach it |
| `"ask"` | The job follows the agent. Improvement reads its past runs and suggests a change for this job, which waits for you |
| `"allow"` | The same, and the change goes live for this job by itself, unless `improve.approval` is `"ask"` |

**A job that makes changes, or has a power only you give** (Leave the sandbox, Use the computer, Starts outside), changes
only when a person applies the change. Allow is greyed out for it, a saved Allow works as Ask, and `improve.approval` does
not matter. A change made by improvement to the agent does not reach it either: it gets a copy of its own first, like a job that is
Off, before that change goes live or when a suggestion for it is applied. A change that did not prove itself is still taken
back by itself, because that restores what was there before.

Each also has a `data` setting (`cron.jobs[].data`; the same row, or `/cron job <id> data internal|external`):

| Setting | What it means |
|---|---|
| Internal (not set, the default) | The job's runs are never given to an external model by improvement. When the model that would read them, or the embedder, is external, the job is skipped and its row says so; an external fallback of an internal model is not used. A chat turn that ran the job is not graded by an external model, nor made into a check by one |
| `"external"` | The job's runs may be read by an external model |

A model is internal when its provider is a self-hosted kind (`ollama`, `vllm`, `llamacpp`, `openai-compat`) at an address of your own:
this machine, a private, link-local or tailnet (100.64.0.0/10) address, a name without a dot, or one that ends in `.local`,
`.lan`, `.internal`, `.home.arpa` or `.ts.net`. Names are not looked up. Any other address is external unless the provider is marked
`"scope": "internal"` in `config.json`, and a mark always wins. The setting covers improvement only: the job itself runs on the agent's model.

- **When a job is frozen.** Just before a change made by improvement goes live, every job that is Off, makes changes or has a power, and has
  no copy yet, gets a copy of the agent's standing instructions and skills. That is before the loop
  applies a change, before an induced or a checked skill is accepted, and before you accept a proposed skill. If the
  copy cannot be made, the change does not go live. A job added later is copied at the next change.
- **Where the copy is.** The instructions are in `<data>/cron-setup/<job id>.json`, the skills in `skills.db`
  under the agent id `job:<job id>`. A run uses them in place of the agent's, for `skill_read` too. A job
  whose copy cannot be read does not run.
- **What you change by hand reaches a frozen job.** The file also holds the agent's instructions as improvement
  last left them. Whatever differs between those and the soul file at the time of a run was changed by hand, on the
  Memory page, with an import or in the file itself: the job gets the same lines added and removed. An edited line
  moves to the end of the job's list. Skills you add, import, seed, revert, trust, switch or forget are changed for the
  frozen jobs in the same step. A skill that improvement wrote does not reach them that way.
- **One thing you change by hand does not reach a frozen job: a line that improvement had rewritten.** The job keeps the
  line it had from before. When you later remove or reword improvement's version, the job still has its own line, beside your
  new one when you reworded it. Reset brings the job in step.
- **Reset** on the job's row removes the job's own setup, a copy or an applied suggestion, and the job follows the
  agent until the next change. Deleting the job removes it too.
- **Ask or Allow after Off**: the job follows the agent again from that moment, and its frozen copy is removed. A change that
  was applied to that job alone stays, on top of the agent as it is now. The same happens when a job in Ask or Allow no longer makes changes or
  has a power. A job that still does keeps its copy, and suggestions are written for the copy. Back at Off, the job is frozen again at improvement's next change.
- **An unproven change is not frozen in.** When a job is frozen while a change to it is being watched, or while a revert waits, the change is
  taken back out first, whatever `improve.approval` says: the record then says `closed: the job was frozen, and the change was taken back`, or `reverted`.
- Both settings are refused for a job that runs a command, and while `improve.improvement` is off. While `improve.jobs_every`
  is `"off"`, Improvement is greyed out and refused; Data is not, because it also covers chat turns that ran the job.

### Suggestions for a scheduled job

The job `improve-jobs` runs once a day while improvement is switched on. `improve.jobs_every` sets another pace (for example `"12h"`)
or `"off"`; it is read when Tenant starts, and a value that is not a length switches the pass off too. With every job at Off, the default, a pass reads nothing. It looks at each scheduled job
in Ask or Allow that has at least three runs since its last suggestion or change, and no suggestion waiting, no change being
watched and no revert waiting:

- **It reads runs that already happened and never runs a job.** It takes the newest ten at most, from
  `cron-history.json` and their run records: the job's prompt, each answer, and whether the run failed, its seconds, tokens, tool
  calls and tool errors. A run its webhook started is left out, here and in the watch below: its payload is not the job's own. So is a run that ended because Tenant stopped, or because the model could not be
  reached, was rate limited or had no balance left; a run that timed out or failed by itself counts. And so is a run made with another prompt than the job has now: the history keeps a
  short digest of the prompt with each run (`prompt_digest`), and a run from before that was kept is not used. A reader lists the real weaknesses the job's owner would see across these runs, twelve at most and
  often fewer, or says that the runs did what was asked; then nothing is proposed. Otherwise the same writer as in
  [the loop](#the-improvement-loop) makes one change: skills, standing instructions, or both. The writer is told what earlier suggestions for this job were and what became of them.
- **A suggestion is not tested.** Its verdict is `suggested, not tested`. When the runs did what was asked, there is nothing to change, or the change is
  refused, the verdict is `nothing to suggest`, and those runs are not read again. When the model cannot be reached
  nothing is recorded, and the next pass reads the same runs.
- **Editing the job's prompt closes a suggestion that waits** (`closed: the job's prompt was edited`) at the next pass; until then Apply is refused.
- **An apply that failed is tried again.** In Allow the next pass applies a suggestion that still waits; the record says why the last try
  failed. When it fails again and the job has three new runs, the record is closed (`closed: it could not be applied`) and those runs are read for a new one.
  It also means that a suggestion made while everything waited for you goes live at the next pass once the job is in Allow and `improve.approval` is `"allow"`.
- **It is not applied twice.** Whether a suggestion still waits is read again under the lock that guards the job's setup.
- **The data setting is read** each time runs, or notes on them, are about to go to a model, not once at the start of a pass.
- **It is a loop record** with the job's name in it, so `tenant improve loop list|show|apply|dismiss|revert|keep|widen` and the card
  "Improvement loops" work on it. The job's row on the Scheduled jobs page shows "Suggestion waiting".
- **Applied, it is for that job only.** The job gets a setup of its own on top of the agent's (`"replaces": false` in its
  `cron-setup` file): the suggested list of instructions, and the suggested skills beside the agent's, in place of one with the same
  name. Every later change to the agent's instructions, yours or improvement's, still reaches the job, and so does every
  change to a skill the suggestion did not touch. When you change a skill by hand that the suggestion rewrote, yours replaces it.
  The job's next run uses it, without a restart.
- **It is not applied** when the job is Off or gone, when its prompt was edited since, or when a skill it rewrites was changed since. Instructions changed
  in between are kept and merged in.
- Switching such a job to Off freezes it at the next change made by improvement, with the changes that were kept.
- The record keeps the setup and the skills the job had before the change (`undo`), the figures of the runs that were read,
  and the answers of the newest three.

### Watching a change to a job

A suggestion that was applied, by Allow or by you, is `being watched`. Once the job has three runs after the change, the next
pass of `improve-jobs` judges it on them. The job is never run for it. The row on the Scheduled jobs page says how many of the
three are in, and the job gets no new suggestion until the change is decided.

- **What is compared.** The three newest runs that were read before the change, with the first three after it, one pair each.
  The judge of [the loop's comparisons](#the-improvement-loop) gets the job's prompt and both answers, blind and in both orders.
  A run that failed loses its pair when the other did not, without asking the judge; a pair of two failed runs says nothing and is not counted.
- **Time and tokens** are the medians of each three. A run that failed or has no figure is left out, and when a side has none at all,
  that figure has no say. A difference under 2 seconds or under 200 tokens counts as none.
- **An internal job is never compared by an external model.** Failures, time and tokens then decide alone, and the record says so.

| Verdict | When |
|---|---|
| `kept` | At least two pairs won, none lost, and neither the median time nor the median tokens over 1.5 times what it was. Or: no pair lost, no run after the change failed, the median time or tokens at most 0.8 times what it was, and neither over 1.2 times |
| `worse` | More pairs lost than won, or all three runs after the change failed |
| `no clear gain` | Anything else |

Why these limits (`cmd/tenant/jobwatch.go`): a better answer is worth some more time or money, but not double, so 1.5 lies between
(`jobWinCostMax`). Three runs vary by chance, so a saving counts from a fifth on (`jobSavingMax`), and only while the other figure
grows by no more than that (`jobSavingAllows`): a job that got faster by spending far more tokens saved nothing. A fast or small job varies by more than
that for no reason, so a difference must also be at least 2 seconds (`jobSecondsMin`) or 200 tokens (`jobTokensMin`). Two pairs won and
none lost is the loop's own rule.

- **`worse` and `no clear gain` are taken back.** With `improve.approval` at `"allow"` that happens in the same pass (`reverted`).
  With `"ask"` it waits for Revert or Keep, on the Quality page or with `tenant improve loop revert|keep <time>`.
  A revert that should happen by itself and fails is tried again at each pass; the record says why the last try failed.
- **A revert** gives the job the instructions and skills from before the change. What you changed by hand in between stays: lines
  added to or removed from the instructions, and a skill you rewrote. A job that had no setup of its own follows the agent again.
  Runs made with the change are not read for the next suggestion.
- **Offered wider.** A change that was `kept` has "Apply to the agent" on the Quality page (`tenant improve loop widen <time>`),
  once. It makes the same change to the agent's own instructions and skills, so every job that is not frozen gets it; jobs that
  are Off are frozen first, as before any change by improvement. It is refused when the agent's version of a skill
  is not the one the change was written for.
- **Closed without a verdict**: when the job was deleted, its setup was reset or replaced, or, while
  the change is being watched, its prompt was edited, Improvement was set to Off or the job switched off. With Off the change is taken back out.
  With an edited prompt it stays live: Reset removes it, and the runs of the new prompt are read for the next suggestion.
- When the model cannot be reached or the time limit is used up, the pairs already judged are kept and the next pass goes on.

A loop goes on only while the live checks, skills, instructions and models are the ones it began with; with
`improve.intake_accept` on, new checks each night start a new loop instead.

## The improvement loop

`tenant improve loop [--check <id>]... [--runs N] [--at-once N] [--yes-apply]` runs one loop on your live checks
(`<data>/eval-checks/own`), or on the ones named. It may change two things: skills, and the standing
instructions in the agent's soul.

| Stage | What happens |
|---|---|
| `baseline` | The checks run three times (`--runs`) with the agent's trusted, switched-on skills and its standing instructions. |
| `reading` | For each work check, and each check without points, a model reads the request, the start of each source file and what the newest run delivered, and lists the 12 most important things that are missing or weak. |
| `proposing` | A model gets those notes, the failed points with how often they failed and why, the skills and the instructions, and writes one change: at most three skills added or rewritten, and a new list of standing instructions if needed. |
| `measuring` | The checks run with the change. If the first run passes no more checks, shown and held back together, than an average baseline run, or its work loses the comparison with the first baseline run on a shown check without points, the change is dropped at once. Otherwise the rest of the runs follow, and the work of each is compared. |
| `done` | The verdict. |

- **Nothing held back is shown.** The model that writes the change sees only points that are not
  [held back](#points-held-back). A check whose points are all held back is run and counted, but neither its
  request nor its work is shown. The same goes for a check without points that is held back as a whole. At
  least one check needs a shown point, or no points and not be held back, or the loop does not start.
- **It is told what was tried.** The model that writes the change also gets the newest 8 earlier loops on the
  same checks that were measured or refused: the skills each one changed, how many instructions it set, why,
  the verdict and what was measured. For shown checks without points that is how many pairs were won, lost and
  tied, and up to six lines on what the judge found lacking in the pairs the change did not win. It is told
  not to propose the same change again.
- **Checks without points are measured by comparison.** Run 1 with the change is paired with baseline run 1,
  run 2 with run 2, and so on. The judge gets the request and both deliveries as text, without being told
  which is which, and says which one a demanding client would rather receive and whether that is clear or
  slight. It is asked twice, with the two swapped. A pair is won, or lost, only when both answers pick the
  same work and at least one calls it clear; everything else is a tie. A tie where both answers picked the
  same work, each time by a slight margin, is recorded and shown with the way it leaned; that does not change
  the verdict. A run that failed counts as having delivered nothing.
- **The rule for comparisons:** `kept` when at least two pairs on shown checks are won and none is lost;
  `worse` when at least two are lost and none is won; otherwise `no clear gain`. Pairs on held-back checks are
  counted apart, and a change that loses more of them than it wins is not kept.
- **Points and comparisons are never added together.** They are different yardsticks: a judge's picks do not
  follow a count of points. A loop with both kinds of check shows both results, keeps a change only when both
  rules say `kept`, and calls it `worse` when either does. Checks of a kind that are all held back can only
  stop a change, not carry it.
- **The verdict on points** follows the rule for a [proposed skill](#checking-a-proposed-skill-before-it-goes-live):
  `kept` when at least two more checks pass in an average run, shown and held back together, and neither
  kind falls by more than one; `worse`; or `no clear gain`. It can also end as `dropped after one run`, `nothing to try`, `could not be measured`, or
  `refused`, when the change repeats a check's id, request or point, or takes the name of a skill that is
  not in use.
- **Runs of one side can go at the same time.** `--at-once N` (1 to 4; without it `improve.at_once`, 4 unless set) runs that many
  runs of the baseline, or of the change, side by side, when the model server can take it. The
  first run with the change always goes alone, so a change that is no better is dropped after
  one run.
- **A change kept by a loop from the command line waits for you**, unless `--yes-apply` was given. One kept by the
  background job or by "Run a loop" goes live by itself unless `improve.approval` is `"ask"`. `tenant improve loop apply <time>`
  makes it live, `dismiss <time>` turns it down. The old text of a skill stays in its history; the old
  instructions are in the record. It is not applied over a skill or instructions that were edited after
  the loop began. A running `tenant serve` reads instructions applied from the command line when it
  starts again.
- **The record** of each loop is `<data>/eval-artifacts/loops/<UTC time>.json`, the newest 200:
  the pass counts of each run, the notes, the change and why, the two gains, each pair with its outcome and the
  judge's reasons, the tallies, the verdict and how long
  each stage took. `tenant improve loop list` and `show <time>` print them. A record that waits for you, or of a job's change that is still being
  watched, is never removed.
- **On the Quality page** the card "Improvement loops" lists the newest 20, and any older one that waits, with their state, the change and the
  counts of each run. A waiting change has Apply and Dismiss there, and "Run a loop" starts one on all your live
  checks. A change applied there is in use at once. An unfinished loop that no
  process is working on shows as stopped; "Run a loop" goes on with it when it was on the same checks.
- **It can be stopped.** Run it again with the same checks and it goes on where it was. Finished runs
  and comparisons are not done again. The runs are in `skill-effect-runs.jsonl`, found by
  [a digest of the setup](#what-a-stored-run-belongs-to), so the next loop on the same setup starts from the same baseline and a change
  that was applied brings its runs along. A run of a check without points is done again when its kept files
  are gone (only the newest 20 runs of a check are kept). An edit to a check's source files is not noticed. When the setup
  changed in between, the unfinished loop is closed and a new one starts.
- **An outage is not a result.** A check that could not be graded is run once more; the second time the loop
  stops with the error and can be run again later.
- **A change that cannot be measured ends.** When the runs with the change, or their comparison, fail on two
  passes in a row and neither pass got further, the loop closes as `could not be measured`, with the reason. The change is
  dropped, and the next loop is told that it was tried. An outage that lasts for two passes ends a change too.
- **Every check must be able to run.** Before the first run, the loop looks whether each check can be run and graded
  as things stand: work checks are switched on, the tools a check needs are there, the quality model has its key.
  If not, it does not start, and says which check and why.
- **The setup holds for a whole loop.** The digest is taken again before and after every run. When a check, the
  configuration, a model or Tenant's version changed, the loop is closed and the run it changed under is not stored, so a
  baseline never mixes two versions. A check added in the meantime does not stop it.
- One loop at a time in a data folder. A lock file, `eval-artifacts/loop.lock`, holds the others off; the
  system lets go of it when the process ends, however it ends.
- **In the background:** `improve.loop_every` (for example `"24h"`; off by default) runs one loop a pass
  on all your live checks, as the job `improve-loop`. A kept change goes live by itself
  unless `improve.approval` is `"ask"`, and `improve.time_limit` bounds a night. The other self-improvement jobs wait while it runs.
- The reader, the writer of the change and the judge of the comparisons are the model that grades turns: the agent's own, or the quality
  model when the saved `egress` permission is allow.

### What a stored run belongs to

A finished run is used again only for the very same setup. Its digest covers:

- the checks that ran, whole;
- the name, description and recipe of each skill the runs had, and the standing instructions;
- the agent's model with its kind, endpoint and tool format, the embedder, and the step limit;
- the model that really grades, with its kind and endpoint: the agent's own when the quality model may not
  see these checks (the saved `egress` permission);
- the parts of `config.json` a run reads: providers, fallbacks and routing, tools, plugins and MCP servers, helpers and run
  limits, the container settings and `improve.work_checks`. Schedules, the dashboard, logs and the like are left out;
- Tenant's version.

It does not cover the rest of the soul, the agent's saved permissions and command rules, or the source files of a work check.

## Interpreting baseline.json

`Baseline.SchemaVersion` MUST equal `eval.BaselineSchemaVersion` or `ReadBaseline` errors. Future schema bumps require explicit migration.

Per-task scores are kept in `task_scores` so paired bootstrap has the raw data. Don't post-process this map — let the Job pass it through `eval.CompareToBaseline`.

`captured_at` is informational only (the regression test uses task-ID pairing, not timestamps). `judge_profile` and `tenant_version` let you spot baselines that drifted because something changed underneath (model swap, tenant upgrade).

## Detection floor

50 tasks gives roughly **12% category-regression sensitivity at 95% confidence** (sample-size math: [arXiv 2410.03492](https://arxiv.org/pdf/2410.03492); [Wolfe](https://cameronrwolfe.substack.com/p/stats-llm-evals)). Smaller regressions get lost in flake.

Path to 5% sensitivity: ~200 tasks. The standing rule from TEN-21 ("every shipped feature ≥ 1 new eval task") is the cheapest way there. Reviewed quarterly.

## Failure modes & their handling

| Failure | What happens |
|---|---|
| Task YAML has unknown field | Load fails at startup with the file path + field name |
| Live-mode task with neither rubric nor points | Validator rejects at load |
| A broken file in `<data>/eval-checks/own` | Skipped with a note; the rest run |
| AgentFactory not configured | Each live task fails with "AgentFactory not configured" — no silent skip |
| Judge LLM returns malformed output | Parser extracts JSON from fences; falls back to integer-scrape; finally returns score=0 with reasoning explaining the failure |
| Judge returns score > 5 or < 0 | Clamped to [0, 5] |
| Ctx cancellation mid-run | Returns partial Report with already-completed task results; no panic |
| Concurrent RunWith calls | Serialized via `runMu`; each gets its own *Report; Harness defaults restored after each |

## References

The v1 design pulls directly from these sources (see also `tasks/eval-harness-plan-v1.md` Appendix B):

- BFCL v3 — [Patil et al., ICML 2025](https://proceedings.mlr.press/v267/patil25a.html)
- τ-Bench `pass^k` methodology — [arXiv 2406.12045](https://arxiv.org/pdf/2406.12045) (Sierra, MIT-licensed)
- LLM-as-judge self-bias — [arXiv 2508.06709](https://arxiv.org/pdf/2508.06709) ("Play Favorites")
- LLM-as-judge length bias — [arXiv 2509.26072](https://arxiv.org/pdf/2509.26072) ("Silent Judge")
- Paired bootstrap CI — Efron 1979; sample-size guidance [arXiv 2410.03492](https://arxiv.org/pdf/2410.03492)
