# Prompt size (TEN-686, TEN-687, TEN-688), 2026-12-16

Three changes on the branch `feat/prompt-size` make the prompt smaller. This note measures
each with the tool-loop eval and continues the
[tool-loop baseline](2026-12-15-tool-loop-baseline.md), whose numbers these runs are
compared with.

- **TEN-686:** a cap on how much of a tool result the model sees. `recall` reads the rest.
- **TEN-687:** on-demand tool loading. The model sees a short catalog and loads a tool with
  `tool_search` / `load_tool` when it needs it.
- **TEN-688:** a long skill is listed by name and read with `skill_read`, not put in the
  prompt whole.

Every run is small: one to three runs per cell. Where a number rests on one or two runs,
the text says so. Nothing here is a statistical result.

## How it was run

```sh
tenant eval --config <config> --data <data dir> --subset tool-loop --gate-only --task-timeout 10m --json > run.json
```

- **Tasks:** `tl-01` to `tl-13` as in the baseline, and from the TEN-686 rerun on `tl-14`
  (a skill that holds a long hold-note procedure; 19 tool calls). A run of 14 tasks is not
  comparable with a run of 13 on totals. Where a table mixes them, the column "without
  tl-10 and tl-14" is the like-for-like one, and it is the only one compared with the
  baseline.
- **Models:** DeepSeek on the lab server (the same model as the baseline), and Opus 5.5
  through `claude -p`, started as the TEN-692 and TEN-693 fixes make it (no tools of its
  own, an empty folder).
- **Builds (all 0.4.3-dev, local builds, 2026-12-16):** TEN-686 first cap `3c95cb4`;
  TEN-686 with `recall` and the line-end cut `5bf022d`; TEN-687 first eval `8ae5a35`;
  TEN-687 after the core-tools fix `4b6d517`; TEN-687 after the wording fix, the build with
  commit `6c60b66`; TEN-688 `ebcffd9`.
- **Baseline for Opus:** the three runs on commit `42fbc75` (12, 13 and 13 of 13). **For
  DeepSeek:** the two connector-build runs on commit `0530cf7` (12 of 13 each).
- **Loading forced on:** `"lazy_tools": true` in the config. With the eval's short tool
  list, loading is off unless it is forced.
  **Skills put in whole:** `"skills_inline": true` on the provider. The default lists a
  long skill by name.
- **Counts per task:** the report's `stats`, as in the baseline: model calls, tool calls,
  prompt tokens, and the tool definitions' tokens in the first call.
- **The eval offers no code execution,** as in the baseline, so `tl-10` (a sum over a
  100 KB, 3,000-row CSV) has to be read through.
- **Run order matters for reading the tables:** every run of a comparison used the same
  config except for the one setting under test.

## TEN-686: a cap on tool results

### First cap (`3c95cb4`)

The result of a tool call is cut at a limit (8,192 tokens for a hosted model, 4,096 on a
self-hosted vLLM server), and the model is told it was cut. The eval did not offer `recall`,
and the note counted bytes, not lines.

| Run | Passed | Model calls | Prompt tokens | Prompt tokens without tl-10 |
|---|---|---|--:|--:|
| DeepSeek, first cap, run 1 | 12 of 13 | 68 | 395,167 | 213,461 |
| DeepSeek, first cap, run 2 | 12 of 13 | 66 | 372,802 | 208,679 |
| DeepSeek, baseline, run 1 | 12 of 13 | 70 | 528,726 | 213,202 |
| DeepSeek, baseline, run 2 | 12 of 13 | 74 | 810,768 | 214,360 |
| Opus, first cap, run 1 | 12 of 13 | 60 | 433,261 | 360,566 |
| Opus, first cap, run 2 | 11 of 13 | 55 | 373,555 | 340,286 |
| Opus, baseline, run 1 | 12 of 13 | 57 | 495,473 | 344,838 |
| Opus, baseline, run 2 | 13 of 13 | 59 | 511,349 | 360,713 |
| Opus, baseline, run 3 | 13 of 13 | 61 | 524,880 | 374,243 |

Tool-definition tokens per first call: 2,386 for DeepSeek and 2,450 for Opus, unchanged.

- **DeepSeek:** the same 12 tasks passed and `tl-10` failed at the 10-minute cap, as in
  the baseline. Without `tl-10` the prompt total did not move. All of the saving is in
  `tl-10`: 181,706 and 164,123 prompt tokens against 315,524 and 596,408 in the baseline
  runs.
- **Opus lost `tl-10`.** It passed in 3 of 3 baseline runs and failed in both capped runs.
  The model read once, saw the cut, and stopped. In the model's own words the read "was cut
  off at 32,768 of 100,046 bytes". It gave an `awk` command to run by hand. It made no
  `recall` call: the eval did not offer one. In run 1 it also skipped lines between its
  two reads, because the note named a byte count and not the line where the text ended.
- `tl-08` failed in Opus run 2 (one model call, no tool call, a total that is not in the
  receipts). It failed the same way in baseline run 1, so it is not an effect of the cap.
  See TEN-694 below.

### Line-end cut, a line number, and `recall` offered (`5bf022d`)

The cut now ends on a whole line and names the line it stopped at. The eval offers
`recall`. Opus only, three runs, 14 tasks.

| Run | Passed | Model calls | Tool calls | Prompt tokens | Without tl-10 | Without tl-10 and tl-14 |
|---|---|--:|--:|--:|--:|--:|
| Run 1 | 13 of 14 | 79 | 91 | 770,131 | 541,398 | 489,616 |
| Run 2 | 12 of 14 | 61 | 682 | 532,528 | 441,662 | 397,447 |
| Run 3 | 14 of 14 | 69 | 101 | 753,908 | 450,284 | 398,421 |
| Baseline, 3 runs (13 tasks) | 12, 13, 13 of 13 | 57 to 61 | 68 to 80 | 495,473 to 524,880 | 344,838 to 374,243 | same |

Tool-definition tokens per first call: 2,548 or 3,046, depending on the task.

- **`tl-10` passed in 2 of 3 runs** (baseline 3 of 3, first cap 0 of 2). A passing run
  costs 228,733 and 303,624 prompt tokens against about 150,636 uncapped, with 4 and 5
  tool calls instead of 2. The model reads the rest with `recall`, and a cut read costs
  more than one whole read.
- **The failing run called `recall` correctly three times** (offsets 32,761, 64,761 and
  96,761), then repeated the last call 298 times with the same arguments, until the
  run's call ceiling, and answered with an unrelated greeting. All 298 were run. That is
  TEN-695.
- **`tl-11` in the same run passed with 299 tool calls** (2 model calls). The calls were
  not recorded, because it passed, so the pattern is inferred from the count.
- **Without `tl-10` and `tl-14`, runs 2 and 3 are 6% to 16% above the baseline** (397,447
  and 398,421 against 344,838 to 374,243), and run 1 is 31% to 42% above, because `tl-12`
  took 16 model calls (129,441 tokens) in that run. Part of the rise is the larger tool
  definitions (the `recall` tool). The runs do not show that the cap saves prompt tokens
  on tasks that never meet a large result.
- **`tl-08` failed in runs 1 and 2:** one model call, no tool call, an answer with figures
  that are not in the receipts. It passed in run 3 with 11 tool calls.
- **`tl-14` passed in 3 of 3.**
- **The cap's saving is on the one task with a large result,** and there it is not a
  saving for Opus: it passes more slowly and costs more tokens than reading the file
  whole, in return for a bounded result size per call.

## TEN-687: on-demand tool loading

The eval's tool list is short. It is the read-only surface plus the nine fixture tools, so
loading is forced on with `lazy_tools` to see what it does.

### Before the core-tools fix (`8ae5a35`)

Loading never shrank the tool list. Only the bare tool registry reported its core tools,
so in a real build nothing was left out of the first call. Fixed in commit `dec7700`.

| Run | Passed | Model calls | Prompt tokens | Without tl-10 | Tool-definition tokens per call |
|---|---|--:|--:|--:|--:|
| DeepSeek, off | 11 of 13 | 64 | 294,158 | 215,883 | 2,386 |
| DeepSeek, forced on, run 1 | 12 of 13 | 64 | 361,598 | 260,455 | 2,676 |
| DeepSeek, forced on, run 2 | 12 of 13 | 64 | 375,865 | 266,869 | 2,676 |
| Opus, off | 12 of 13 | 63 | 749,609 | 348,616 | 2,450 |
| Opus, forced on, run 1 | 12 of 13 | 61 | 575,712 | 438,519 | 2,740 |
| Opus, forced on, run 2 | 12 of 13 | 60 | 543,049 | 431,177 | 2,740 |

- **The tool definitions grew by 290 tokens a call** (the two helper tools and the catalog,
  with nothing left out). Without `tl-10`, the prompt grew by about 24% to 25% against the
  earlier runs of the same task set (DeepSeek 208,679 and 213,461; Opus 340,286 and
  360,566), and by 21% to 24% against the "off" run of this build.
- **Nothing was lost to loading.** The tasks that failed are not loading failures.
  DeepSeek off failed `tl-07` once (a wrong final answer, 4 model calls; it passed in
  both runs before) and `tl-10`. Opus off failed `tl-11` once (one model call, no tool
  call, an empty answer) and passed `tl-10` once at 400,993 prompt tokens. All of this is
  one run each, and it looks like run-to-run noise.
- `tl-10` failed in both forced-on Opus runs, as it did in the first-cap runs of TEN-686.

### After the core-tools fix, loading forced on, before the wording fix (`4b6d517`)

Now the tool definitions do shrink. Opus, one run off and two runs on, 14 tasks.

| Run | Passed | Model calls | Prompt tokens | Without tl-10 | Without tl-10 and tl-14 | Tool-definition tokens per first call |
|---|---|--:|--:|--:|--:|--:|
| Opus, off | 13 of 14 | 67 | 750,462 | 446,827 | 382,196 | 3,046 (3,144 with skills) |
| Opus, forced on, run 1 | 13 of 14 | 101 | 728,520 | 509,595 | 427,918 | 792 (889 on tl-14) |
| Opus, forced on, run 2 | 12 of 14 | 120 | 842,019 | 623,153 | 515,355 | 792 (889 on tl-14) |

- **The first call is 2,254 tokens smaller** (3,046 to 792), but the runs cost more in all:
  101 and 120 model calls against 67, and 12% and 35% more prompt tokens without `tl-10`
  and `tl-14`.
- **The failures are the cause.** `tl-12` failed in both runs, and `tl-14` in run 2, with
  17 model calls each (the ceiling is 16 model calls in the loop, and the answer said the
  work was "not finished"). `tl-07`, the 13-call fan-out, took 5 and 17 model calls
  against 3.
- **What the model did.** After a load, Tenant's text said "call it on your next step".
  Opus then loaded one tool per reply and made one call per reply. A 13-call fan-out used
  up the ceiling. Nothing was dropped or refused: the tools were all there, one reply at
  a time.

### After the wording fix, loading forced on (commit `6c60b66`)

The catalog and the load results now say to load every tool at once and to make
independent calls together. Opus, two runs, 14 tasks.

| Run | Passed | Model calls | Prompt tokens | Without tl-10 | Without tl-10 and tl-14 | Tool-definition tokens per first call |
|---|---|--:|--:|--:|--:|--:|
| Opus, off (one run, `4b6d517`) | 13 of 14 | 67 | 750,462 | 446,827 | 382,196 | 3,046 (3,144) |
| Opus, forced on, run 1 | 14 of 14 | 77 | 595,401 | 376,180 | 333,855 | 792 (889) |
| Opus, forced on, run 2 | 13 of 14 | 70 | 560,067 | 340,691 | 293,194 | 792 (889) |

- **`tl-07` is back to 4 model calls** (3 off). `tl-12` is back to 4 (3 off); `tl-14` is 6
  and 7 (8 off).
- **Without `tl-10` and `tl-14`, the prompt is 13% and 23% below the off run,** for 10 and
  3 more model calls. A saving of about 2,250 tokens on every call outweighs the extra
  calls on this task set.
- **The one failure in run 2 is `tl-13`:** one model call, no tool call. It is the same
  shape as TEN-694. The failing reply is not kept in the report, so what it said is not
  known.
- **This rests on two runs against one run off,** and the off side of this build was not
  repeated (the next section has one more pair on the final build). The off runs on the previous build (TEN-686 `5bf022d`, without
  tl-10 and tl-14) were 489,616, 397,447 and 398,421, so the off side alone moves by up to
  23%. Both forced-on runs here (333,855 and 293,194) are below all four off figures, but
  the saving is a few runs wide. Treat "loading saves prompt tokens" as likely, not as
  established.
- **`tl-10` passed in both runs** at 219,221 and 219,376 prompt tokens (303,635 off).

### After the review fixes (the branch at `6136fde`, built with the TEN-692 and TEN-693 fixes)

Two reviewers read the branch. Their fixes touch what the model sees: the catalog moved
ahead of the helper roster and the skills, its lines are cleaned and labelled as the tool
provider's words, and a tool the model's gates deny is left out. One run each, Opus, 14
tasks, to see that nothing was lost.

| Run | Passed | Model calls | Prompt tokens | Without tl-10 | Without tl-10 and tl-14 | Tool-definition tokens per first call |
|---|---|--:|--:|--:|--:|--:|
| Opus, off | 14 of 14 | 69 | 768,445 | 465,072 | 416,140 | 3,046 (3,144) |
| Opus, forced on | 14 of 14 | 77 | 598,702 | 378,206 | 330,041 | 792 (889) |

- **Nothing was lost.** Both runs passed all 14, and no task took more than four model
  calls beyond its tool calls.
- **Forced on is 21% below off** without `tl-10` and `tl-14` (330,041 against 416,140),
  for 8 more model calls. That agrees with the two runs before the review fixes (333,855
  and 293,194 against 382,196).
- This is one run a side. An earlier forced-on run of this build was lost to a full disk
  and is not counted.

### On the self-hosted server

DeepSeek on the lab server, 14 tasks, build `4b6d517`:

| Run | Passed | Model calls | Prompt tokens | Without tl-10 | Tool-definition tokens per first call | Seconds |
|---|---|--:|--:|--:|--:|--:|
| Off | 13 of 14 | 70 | 482,200 | 274,773 | 2,942 (3,034) | 1,528 |
| Forced on | 8 of 14 | 123 | 432,093 | 395,249 | 746 (838) | 5,119 |

- **Forced on, six tasks failed** (`tl-01`, `tl-03`, `tl-05`, `tl-09`, `tl-10`, `tl-12`).
  In the two replies the report keeps (`tl-01`, `tl-03`), the model says it loaded the
  tools, then could not call them: a repeat `load_tool` answered "already loaded, call it
  directly" and left the schema out. On this server that line was the model's only copy of
  the schema, so it loaded again and again. `tl-01` and `tl-03` used 17 model calls each,
  `tl-05` and `tl-09` 13, `tl-12` 10, and the recorded calls of those tasks show the model
  turning to `memory_search` and `os_list_dir` instead of the fixture tools.
- The smaller prompt total is not a saving: five tasks ended at the 10-minute cap, and
  without `tl-10` the forced-on run used 44% more.
- **The fix is in `6c60b66`:** a repeat `load_tool` gives the schema again. A unit test
  covers it.
- **The rerun with the fix was not completed.** It was stopped at 50 minutes with no
  result. The same eval takes 25 minutes with loading off, and took 85 forced on before
  the fix. A second run of the pre-fix build was cancelled and holds no results. The cause
  of the slowness is not established and has its own ticket (TEN-696). The self-hosted
  result with the fix is therefore not known.

### Decision

On-demand loading switches on by itself above 40 tools, on hosted providers only. On a
self-hosted server (the vLLM, Ollama, llama.cpp and `openai-compat` provider kinds) it is on
only when the owner sets it, with `lazy_tools` or with `lazy_tools_above` on the provider.
The eval never crosses 40 tools, so the automatic switch was not exercised here.

## TEN-688: long skills listed by name

A skill above a size is listed by name and read with `skill_read`. Compared with the
default of the earlier builds, every skill body in the prompt (`skills_inline`). Build
`ebcffd9`, 14 tasks, two runs each.

| Run | Passed | Model calls | Prompt tokens | Without tl-10 | Without tl-10 and tl-14 | Tool-definition tokens per first call |
|---|---|--:|--:|--:|--:|--:|
| Opus, listed, run 1 | 12 of 14 | 65 | 444,725 | 411,453 | 359,705 | 2,450 (2,548) |
| Opus, listed, run 2 | 14 of 14 | 70 | 720,345 | 423,385 | 364,802 | 2,450 (2,548) |
| Opus, whole, run 1 | 14 of 14 | 70 | 814,755 | 416,962 | 372,233 | 2,450 (2,548) |
| Opus, whole, run 2 | 14 of 14 | 65 | 490,638 | 408,058 | 363,116 | 2,450 (2,548) |
| DeepSeek, listed, run 1 | 13 of 14 | 73 | 395,177 | 242,736 | 216,685 | 2,386 (2,478) |
| DeepSeek, listed, run 2 | 13 of 14 | 72 | 337,109 | 246,827 | 219,440 | 2,386 (2,478) |
| DeepSeek, whole, run 1 | 13 of 14 | 69 | 310,421 | 244,430 | 215,514 | 2,386 (2,478) |
| DeepSeek, whole, run 2 | 13 of 14 | 67 | 314,623 | 233,988 | 215,069 | 2,386 (2,478) |

- **The skill in the first call:** `tl-14`'s skill costs 62 tokens listed and 339 whole
  (277 fewer). `tl-12` and `tl-13` use 179 tokens in both.
- **On `tl-14`, the listed skill costs more.** The skill is read with one extra model call
  when the task uses it, and that call carries the whole prompt again. Opus used 7.5
  model calls and 55,166 prompt tokens listed (2 runs) against 6.0 and 44,836 whole;
  DeepSeek 6.0 and 26,719 against 5.0 and 23,918. The saving is on the tasks that do not
  use the listed skill, and the eval has none: there the difference is the 277 tokens a
  call, which the table shows only as noise (the runs differ by more than that).
- **Without `tl-10` and `tl-14`, nothing separates the two settings:** Opus 359,705 and
  364,802 listed, 372,233 and 363,116 whole; DeepSeek 216,685 and 219,440 against 215,514
  and 215,069.
- **Pass and fail.** `tl-14`, `tl-12` and `tl-13` passed in all 16 runs. DeepSeek failed
  `tl-10` in all four runs (10-minute cap, as in the baseline). Opus listed run 1 failed
  `tl-10` (stopped after one read and gave a shell command) and `tl-09` (one model call,
  no tool call, 11 failed sign-ins reported, none of it from the log). The other three
  Opus runs passed all 14.

## Other findings

- **TEN-694, Opus answers with invented data and no tool call.** Seen on `tl-08` in the
  TEN-686 runs (`3c95cb4` run 2, `5bf022d` runs 1 and 2), and on `tl-09` in the first
  TEN-688 listed run. In one `tl-08` run of the TEN-687 build `4b6d517` (loading off) the
  answer said it had listed the folder (ten files of 81 bytes) and then hit a tool-call
  limit, in one model call with no tool call recorded. The one failure with loading forced
  on after the wording fix (`tl-13`) has the same shape.
- **TEN-695, 298 identical `recall` calls in one reply.** Described above (TEN-686,
  `5bf022d`, run 2). All were run.
- **The Opus tool-definition size depends on the build,** not only on the setting: 2,450
  (baseline and TEN-688 `ebcffd9`), 2,548 or 3,046 (TEN-686 `5bf022d`), 3,046 or 3,144
  (TEN-687 `4b6d517`, loading off). Compare tool-definition sizes inside one build only.
- **`tl-10` on DeepSeek failed in every run in this note:** it reads the file in pages
  until the 10-minute cap, with or without `recall`.

## What was not tested

- **Opus through the API.** It needs the owner's Anthropic key. These runs measure the
  text tool format through `claude -p` only.
- **A tool set above 40 tools.** The eval has fewer. The automatic switch to
  on-demand loading, and the saving a long list would give, were not measured. Loading was
  forced on for every run shown.
- **The self-hosted rerun with the repeat-load fix.** It was stopped at 50 minutes with
  no result. Whether loading, with the fix, works on the lab server is not known. The
  slowness has its own ticket (TEN-696).
- **Loading on DeepSeek after the wording fix:** not run for the same reason.
- **A listed skill that is not used.** TEN-688's saving is there, and no task of the eval
  has it.
- **More than three runs of any cell.** Every comparison above has one to three runs a
  side.
