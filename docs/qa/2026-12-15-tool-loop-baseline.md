# Tool-loop baseline (TEN-684), 2026-12-15

The numbers the tool-loop tickets (TEN-686, TEN-687, TEN-688, TEN-689) are judged against.
Nothing in this run changes how Tenant behaves; it measures it.

## How it was run

```sh
tenant eval --subset tool-loop --gate-only --task-timeout 10m --json > run.json
```

- **Tasks:** the 13 tasks of `internal/eval/tasks/tool-loop/`. Seven call the fixture
  connector (`fixture_*`, served in-process through `mcpremote.OpenStdio`). Four read the
  fixture folder with `os_read_file`. Two need a skill to know the answer's form. Each
  passes or fails on its `must_call` and `response_substring_any` check alone. No Quality
  model grades it.
- **Tools offered:** the eval's read-only surface (the `os` and `web` plugins, cut to what is
  not gated) plus the nine fixture tools. The tool definitions take 2,386 tokens in the
  first model call of every task.
- **Counts per task** (the report's `stats`):
  - model calls: every call the turn made, a forced or empty-answer synthesis included;
  - tool calls;
  - prompt and completion tokens, from the turn's run record;
  - the tool definitions' tokens in the first call.
- **Cap:** 10 minutes per task.
- **Sensitive egress:** the eval approves egress to the fixture connector only (see
  "The information-flow guard" below). Every other outbound tool still meets the refusal.

## DeepSeek-V4.1-Flash (lab vLLM, `DeepSeek-V4.1-Flash-1214-NVFP4`)

Two runs of the same build. The counts are from run 1.

| Task | Run 1 | Run 2 | Model calls | Tool calls | Prompt tokens | Completion tokens | Seconds |
|---|---|---|--:|--:|--:|--:|--:|
| tl-01-single-mcp | pass | pass | 2 | 1 | 6,682 | 51 | 3 |
| tl-02-single-file | pass | pass | 2 | 1 | 6,722 | 117 | 3 |
| tl-03-chain3-mcp | pass | pass | 4 | 3 | 13,707 | 235 | 6 |
| tl-04-chain4-mcp | pass | pass | 3 | 4 | 10,322 | 475 | 9 |
| tl-05-chain9-mcp | pass | pass | 10 | 9 | 36,394 | 606 | 14 |
| tl-06-chain9-files | pass | pass | 10 | 10 | 39,810 | 943 | 18 |
| tl-07-fanout-mcp | pass | pass | 3 | 13 | 11,804 | 677 | 12 |
| tl-08-fanout-files | pass | pass | 3 | 11 | 11,461 | 1,145 | 16 |
| tl-09-large-mcp | pass | pass | 2 | 1 | 9,218 | 2,059 | 27 |
| tl-10-large-file | fail | fail | 10 | 13 | 241,402 | 36,426 | 600 |
| tl-11-chain3-mcp-search | pass | pass | 4 | 3 | 13,778 | 216 | 6 |
| tl-12-skill-reorder | pass | pass | 3 | 14 | 12,479 | 769 | 13 |
| tl-13-skill-incident | pass | pass | 9 | 8 | 34,005 | 605 | 12 |
| **Total** | **12/13** | **12/13** | **65** | **91** | **447,784** | **44,324** | |

**Repeatability:** both runs gave the same pass or fail on all 13 tasks (100%; the bar is
90%). Run 2 spent 662,618 prompt tokens in all. The difference is tl-10, which read
further before the cap (456,107 tokens against 241,402).

What the run shows:

- **Chains cost a model call per link.** The nine-ticket chain (tl-05) took 10 calls and
  36,394 prompt tokens, and the nine-file trail (tl-06) 10 calls and 39,810. The prompt
  grows with every result, so tokens rise faster than the link count. DeepSeek is not held
  to 5 steps a turn: it has no profile of its own here, so `plan_loop_ceiling` does not
  apply.
- **Fan-outs are cheap.** DeepSeek sent the 12 warehouse lookups (tl-07, tl-12) and the 10
  receipts (tl-08) as parallel calls in one or two steps. Without a profile no
  `max_parallel_tools` limit applies, so the ticket's extra run with that value raised
  from 1 to 3 has nothing to change for this model and was not made.
- **A large result is the one failure.** tl-10 asks for a sum over a 3,000-row, 100 KB
  CSV. In run 2 DeepSeek paged through it 120 rows at a time, summing in its head, and
  had reached row 1,800 when the cap ended it. In run 1 it wandered into the other
  fixture files first. Either way, 241,000 to 456,000 prompt tokens went on one question.
  (Earlier runs of the same tasks, before the review fixes, stopped at the cap the same
  way.)
  The eval cuts `os_python` (it needs an exec approval), so the model had no way to
  compute the sum. This is the case TEN-689 is for.
- **The model filters at the source when it can.** tl-09's full audit log is 67 KB. Both
  runs asked the connector for one user's entries and paid 9,218 prompt tokens.
- **Both skill tasks passed.** The answer form of tl-12 and tl-13 is only in the skill, so
  DeepSeek read the inline skill body each time. TEN-688 must keep that.

## The information-flow guard

A connector's results are labelled sensitive (`remote_mcp`), and connector tools are
outbound. A later call whose arguments carry a token of 8 or more characters from such a
result needs the person's approval (`sensitive_egress`). That holds even when the call goes
back to the same connector. In the eval nobody can approve, so before the eval approved
egress to the fixture connector, a diagnostic run on the same model failed these tasks:

- **tl-03:** `SKU-ROPE`, from the order, could not go to `fixture_item_info`.
- **tl-04:** the order's SKUs could not go to `fixture_item_info`.
- **tl-11:** `SKU-VALVE` could not go to `fixture_item_info`. The model said the guard
  "appears to be misfiring".

`T-104` and the other ticket ids are shorter than 8 characters, so the ticket chains were
never stopped.

In a live session the person is asked at each such step. In an unattended run (cron) the
chain stops. Whether a connector's own data going back to the same connector should count
as leaving is a decision for the owner. It is recorded on TEN-684.

## DeepSeek again, on a build with the connector changes

The same tasks ran twice more on a build of main with this eval and the connector batch
(TEN-690, TEN-685, TEN-691): `0.4.3-dev`, a local merge, commit `0530cf7`.

| Run | Passed | Model calls | Tool calls | Prompt tokens | Prompt tokens without tl-10 |
|---|---|---|---|---|---|
| Baseline, run 1 | 12 of 13 | 65 | 91 | 447,784 | 206,382 |
| Baseline, run 2 | 12 of 13 | 72 | 94 | 662,618 | 206,511 |
| Connector build, run 1 | 12 of 13 | 70 | 104 | 528,726 | 213,202 |
| Connector build, run 2 | 12 of 13 | 74 | 95 | 810,768 | 214,360 |

- **Nothing changed pass or fail.** The same 12 tasks passed in all four runs, and tl-10 is
  the one failure in all four: three stopped at the 10-minute cap, and one ended at 589
  seconds with a sentence about its next page and no answer.
- **Tool definitions are the same size:** 2,386 tokens in the first call of every run.
- **Compare without tl-10.** Its prompt total differs by more than 200,000 tokens between
  two runs of one build, which is more than any change measured here. A total that
  includes it says nothing.
- **Without tl-10 the connector build uses 3.6% more prompt tokens.** All of it is one more
  model call in tl-06 (10 to 11) and in tl-08 (3 to 4), in both runs. Both are file tasks
  that call no connector tool. The cause is not known.
- **The connector tasks moved no more than they do between two runs of one build.**

TEN-686, TEN-687 and TEN-688 are built on top of the connector batch, so they are compared
against the two connector-build runs, without tl-10.

## Claude Opus 5.5 (`claude-opus-5-5`)

**Through `claude -p` (the `claudecode` provider): run twice, and not a measure of the tool
loop.** On the connector build, with claude CLI 2.1.286 signed in with a subscription, 4 of
13 and then 2 of 13 tasks passed, and only tl-09 passed both times. The reports show why:

- **The CLI kept its own tools.** The model called Tenant's tools as if they were the
  CLI's, was told "No such tool available", and searched the CLI's tool list for them. The
  text tool call Tenant parses was written for 23 calls in run 1 and 6 in run 2; DeepSeek
  makes about 100.
- **Files were read outside Tenant.** tl-02, tl-06, tl-08 and tl-10 got the right answer in
  both runs with no Tenant tool call at all: the CLI's own file tools read the fixtures.
  The gate failed them for the missing calls.
- **The operator's own Claude Code setup was loaded,** connectors included: the answers
  name connectors that are no part of Tenant.
- **The working folder was the one the eval was started in,** and one task found an
  earlier run's report there.
- **Every model call carried at least 55,000 prompt tokens** (DeepSeek: about 3,300), 2.4
  million for the 13 tasks.

The provider started the CLI with its tools, the operator's connectors and settings, and
the current folder. That is TEN-692.

**Through `claude -p` with the TEN-692 fix: 11 of 13, then 12 of 13.** The fix starts the
CLI with no tools, connectors, settings or skills of its own, in an empty folder, with
Tenant's system prompt. Build `0.4.3-dev`, a local merge, commit `87a4aa7`, 2026-12-16.

| Run | Passed | Model calls | Tool calls | Prompt tokens | Completion tokens | Seconds |
|---|---|---|---|---|---|---|
| Before the fix, run 1 | 4 of 13 | 24 | 23 | 2,470,200 | 11,175 | 183.5 |
| Before the fix, run 2 | 2 of 13 | 19 | 6 | 2,361,931 | 9,188 | 159.5 |
| Fixed, run 1 | 11 of 13 | 45 | 66 | 411,989 | 8,149 | 115.0 |
| Fixed, run 2 | 12 of 13 | 55 | 76 | 410,241 | 9,354 | 129.2 |
| DeepSeek, connector build, run 1 | 12 of 13 | 70 | 104 | 528,726 | 39,766 | 735.2 |
| DeepSeek, connector build, run 2 | 12 of 13 | 74 | 95 | 810,768 | 36,238 | 731.2 |

- **Tenant's tools are the ones called.** No failed answer mentions a missing tool, a
  connector that is not Tenant's, or an earlier report, and every passed task has Tenant
  tool calls on record.
- **Opus passes the large-CSV task both times,** in 17 seconds: 1 tool call and 77,402
  prompt tokens in one run, 2 calls and 150,553 in the other. That is the size of the
  whole file per read. DeepSeek pages through it until the 10-minute cap.
- **It makes fewer model calls than DeepSeek for the same work** (45 and 55 against 70 and
  74). The 12 warehouse lookups take 3 model calls and 13 tool calls, the 10 receipts 3
  and 11. A whole run takes about two minutes.
- **The three failures are one defect, TEN-693.** In tl-06 (both runs) and tl-13 (run 1),
  after several correct calls the model wrote the next one in Claude's own
  `<invoke name="…">` form. Tenant asks for another text format and does not parse that
  one, so it took the text as the answer and the turn ended in the middle of the chain.
- **12 of the 13 outcomes repeated.** Only tl-13 differed between the two runs.
- **The numbers carry what the account adds.** Settings an organization's administrator
  manages still apply to the CLI, instructions it adds to every call included: about
  1,200 tokens a call on the account used here. Tool definitions were 2,450 tokens.

**Through `claude -p` with the TEN-693 fix as well: 12, 13 and 13 of 13.** The provider
now reads a call written in Claude's own form, and shows the model its earlier calls in
the format it is asked for. Build `0.4.3-dev`, a local merge, commit `42fbc75`, 2026-12-16.

| Run | Passed | Model calls | Tool calls | Prompt tokens | Completion tokens | Seconds |
|---|---|---|---|---|---|---|
| Run 1 | 12 of 13 | 57 | 68 | 495,473 | 10,152 | 142.5 |
| Run 2 | 13 of 13 | 59 | 79 | 511,349 | 9,445 | 133.9 |
| Run 3 | 13 of 13 | 61 | 80 | 524,880 | 10,032 | 141.6 |

- **tl-06 and tl-13 passed all three runs,** in 10 and 9 model calls each time. The chains
  now run to their end, which is where the extra prompt tokens come from.
- **Every task but one had the same outcome in all three runs.**
- **The one failure is an invented answer, TEN-694.** In run 1, tl-08 (ten receipts to add
  up) got one model call and no tool call: the model gave a total of 742.30 EUR with a
  table of ten figures and a store name, none of which is in the receipts. It passed in
  the other two runs and in both runs before. That is 1 of 5 runs of the task and 1 of
  65 task runs on the fixed builds.

These three runs are the Opus baseline that TEN-686, TEN-687 and TEN-688 are compared
against on this provider.

**Through the API: not run.** It needs the owner's Anthropic key, entered in the owner's
own terminal. It would measure Anthropic's own tool calls, where the runs above measure the
text format.
