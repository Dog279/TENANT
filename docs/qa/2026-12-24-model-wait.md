# The model wait, measured (TEN-732), 2026-12-24

TEN-732 asked three questions about time spent waiting for a self-hosted model. This note
gives each one a verdict, with the numbers behind it, and ends with drafts for the tickets
that should follow.

| Question | Verdict |
|---|---|
| 1. A second full read of the prompt soon after a task starts | **Seen again, cause not proven.** In all 3 tasks that began with a cold read and had a second step, that step was as slow as a cold read too, though Tenant had only added to the end of the prompt. The same shape sent by hand did not do it. Two other full reads, at the start of a new message, do have a proven cause in Tenant (FT-B) |
| 2. Does a reasoning effort reach vLLM? | **Answered.** The old nested field did nothing. The top-level field reaches the model, and `low` cut reasoning on 8 of 8 prompts. Fixed in this branch |
| 3. Other clients on the same server | **Open.** The mechanism is known and the server's counters fit it. Tonight's samples are too few to show the slowdown itself |

Every sample here is small: one night, one server, one model. Times include whatever other
clients were doing on the server, which these runs could not see.

## How it was run

- **Build:** commit `c752c91`, the branch with the TEN-731, TEN-732 and TEN-735 changes.
- **Server:** a self-hosted vLLM server, version `0.36.0rc1.dev217`, with a Mistral-format
  model. It is shared with other users and stayed in use.
- **Limit:** about 100 requests for one investigation, out of care for the other users. A
  pilot had used 12, so this run was held to 80 of any kind. It used exactly 80.

| Part | Requests | What |
|---|--:|---|
| Effort | 35 | 26 chats (one of them refused, as intended), 9 `/detokenize` |
| Prompt layout | 4 | 2 chats, 2 `/detokenize` |
| The same request twice | 2 | 2 chats |
| A throwaway Tenant | 24 | 20 chats, 4 `/v1/models` |
| Server counters | 1 | 1 read of `/metrics` |
| A second read, by hand | 14 | 14 chats |
| **Total** | **80** | 64 chats, 11 `/detokenize`, 4 `/v1/models`, 1 `/metrics` |

The throwaway Tenant talked to the server through a small recorder on the same machine. It
wrote down sizes, hashes and times, never a message. It answered `/tokenize` itself with an
error, which makes Tenant count by its own estimate, and it refused the 25th request.

**What went differently from the plan:**

- **Question 3 was cut to one read of the counters.** The plan was one read every 100
  seconds with the requests left over. When the second full read showed up in the Tenant
  runs, those requests went to looking for its cause instead.
- **The Tenant had no tool that reads files,** because file access is a feature that is off
  until it is turned on. The messages asked for files, so the model tried helpers, connected
  servers and memory, then said that it could not. No file was read. The tasks still had
  several steps, which is what was being measured.
- **The Tenant found a local embedding model,** so tools were ranked for each message. The
  plan expected that they would not be. This is what made FT-B visible.
- **The last run ended early.** Its third step was the 25th request.

## Question 2: reasoning effort

One question, one token of answer, each setting once. The rendered prompt was read back from
the server.

| Field sent | Status | Prompt tokens | Effort in the prompt the model saw |
|---|---|--:|---|
| none | 200 | 22 | `high` |
| `reasoning_effort: none` | 200 | 22 | `low` |
| `reasoning_effort: minimal` | 200 | 22 | `low` |
| `reasoning_effort: low` | 200 | 22 | `low` |
| `reasoning_effort: medium` | 200 | 22 | `high` |
| `reasoning_effort: high` | 200 | 22 | `high` |
| `reasoning_effort: xhigh` | 200 | 22 | `max` |
| `reasoning_effort: max` | 200 | 22 | `max` |
| `reasoning: {effort: low}`, as Tenant used to send | 200 | 22 | `high`, token for token the same prompt as no field |
| `reasoning_effort: ludicrous` | 400 | | refused, with the list of accepted values |

Then eight short puzzles, each with no field and with `low`, at temperature 0 with one seed.

| Prompt | Reasoning tokens, no field | `low` | Seconds, no field | `low` |
|--:|--:|--:|--:|--:|
| 1 | 115 | 38 | 9.7 | 2.1 |
| 2 | 80 | 39 | 3.6 | 2.2 |
| 3 | 130 | 99 | 6.9 | 4.5 |
| 4 | 114 | 76 | 4.8 | 3.4 |
| 5 | 136 | 54 | 6.0 | 2.7 |
| 6 | 52 | 24 | 2.5 | 1.9 |
| 7 | 161 | 82 | 7.8 | 3.8 |
| 8 | 19 | 16 | 1.3 | 1.0 |

`low` used fewer reasoning tokens on 8 of 8 prompts (one-sided sign test, p = 0.004): 47
fewer on average, and 2.6 seconds less. The answers were the same on all eight.

**Verdict.** The fault was real and the fix works: the nested field never reached the model,
the top-level one does, and the server checks its value. In the last Tenant run, with
`"reasoning": "low"` in `config.json`, every request carried `low`. Two things to know:

- **This model has three levels, not seven.** `none` still reasons, at the `low` level, and
  `medium` is the same as `high`. What a level does is up to the model.
- **Sending nothing means `high` here.** So `low` is the first thing to try when this model
  thinks for long.

## Question 1: a second full read

### Where things sit in the prompt

On this server the prompt is: the system message, the tools array, the effort setting, then
the conversation. So a change to the system message or to the tools makes the server read
everything after it again. A change of effort costs the whole conversation.

With `tool_choice: "none"` the tools stay in the prompt (155 prompt tokens). With no tools
array they are gone (98). So on this server the first try at a forced final answer does not
move the top of the prompt, and only the second try, without tools, does.

### Can the server say what it reused?

Not as it is started now. The same 5,025-token request sent twice came back with no cached
count either time, but took 2.4 s and then 0.6 s. The cache works; it is not reported. So
`turns/1007` printed no line in these runs, and will print none on this server until it is
restarted with `--enable-prompt-tokens-details`. Everything below is judged by the time to
the first byte.

From the requests sent by hand, **a cold read of about 5,000 tokens takes 2.3 to 2.9 s, and
a cached one 0.4 to 1.0 s.**

### The Tenant runs

"Unchanged from the start" is how many messages at the start of the request are byte for byte
those of the earlier request it is closest to. "Same tools" says whether the tools array is
too. Where it says 0, the comparison is with the request before it. The helper's four requests
and the two picture checks at start are left out.

| Task | Step | Messages | Unchanged from the start | Same tools | Prompt tokens | First byte, s | Reads like |
|---|--:|--:|--:|---|--:|--:|---|
| L1: read three files | 1 | 2 | new | new | 5,814 | 2.8 | cold |
| | 2 | 4 | 2 of 2 | yes | 5,979 | 2.5 | **cold** |
| | 3 | 6 | 4 of 4 | yes | 6,086 | 1.2 | cached |
| | 4 | 9 | 6 of 6 | yes | 6,382 | 1.1 | cached |
| | 5 | 11 | 8 of 9 | yes | 6,443 | 0.6 | cached |
| | 6 | 13 | 10 of 11 | yes | 6,673 | 0.9 | cached |
| L1b: the same message again | 1 | 15 | 12 of 13 | yes | 6,871 | 0.9 | cached |
| | 2 | 17 | 14 of 15 | yes | 7,014 | 1.1 | cached |
| L2: remember a fact, then read a file | 1 | 19 | 0 | **no** | 7,184 | 3.4 | cold |
| | 2 | 21 | 18 of 19 | yes | 7,258 | 4.1 | **cold** |
| | 3 | 23 | 20 of 21 | yes | 7,370 | 1.1 | cached |
| L3: a sum | 1 | 25 | 0 | yes | 7,550 | 3.3 | cold |
| L4: after a restart, on-demand tools, effort `low` | 1 | 3 | new | new | 3,135 | 1.6 | cold |
| | 2 | 5 | 2 of 3 | yes | 3,684 | 2.2 | **cold** |
| | 3 | 8 | 4 of 5 | yes | | not sent | |

Where one message is missing from "unchanged", it is the last one: the recalled memory, which
always moves to the end.

**Per run:**

- **Within a task, Tenant only added to the end,** in all ten later steps. The system
  message and the tools array never changed. No cause of a second read inside Tenant was seen.
- **L1, L2 and L4: the second step still read like a cold one.** Every later step was fast.
  See the next section.
- **L1b: a new message with nothing changed at the top costs nothing.** Its first step was
  as fast as a later step.
- **L2, first step: a new message re-read everything.** The tools were the same 24, but two
  had swapped places. With an embedding model, tools are ordered by how close they are to the
  message, and when all of them fit the order is not held from one message to the next
  (`searchRanked` in `internal/toolmux`; `Agent.turn` skips `stickToolSet` when the whole
  catalogue is offered). The order is in the tools array and in the system message.
- **L2, after the save: TEN-731 holds.** The fact was written to the profile during step 1.
  The system message did not change in steps 2 and 3.
- **L3, first step: the saved fact arrived.** The profile sits near the top of the system
  message, so the next message re-read everything after it.
- **L4: loading a tool in the middle of a task left the tools array alone.** The model called
  `load_tool` in step 2, and step 3 had the same array.

### The second step after a cold first step

This looks like what TEN-732 describes. Four trials by hand tried to make it happen without
Tenant. Each used a fresh text of about 5,000 tokens and then added to the end of it. Seconds
are for the whole request, one output token unless the table says more.

| Trial | First, cold | Then | Then |
|---|--:|--:|--:|
| Add a round at once | 2.9 | 0.7 | 0.4 |
| Wait 10 seconds, then add | 2.3 | 1.0 | 0.7 |
| The same request again, then add | 2.6 | 0.7 | 1.0 |
| The first request writes 300 tokens, then add | 15.3 (300 tokens) | 0.8 | |

None of them did it: the second request was cached every time. A fifth trial, with tools and
tool calls, showed that the server's prompt also only grew at the end (5,132 of 5,132 tokens
unchanged, then 5,212 of 5,212). Its times do not settle anything: each reply wrote 60
tokens, and writing them took most of the time.

**What is ruled out for these runs:** a change in what Tenant sends, the way the server
renders it, the wait between steps, and a long first answer.

**What is not:** L1's second step ran at the same moment as the helper's first request, a
cold read of 3,667 tokens, which may explain that one. In L2 and L4 nothing else of this
Tenant was running, but another client's request may have held them up. The time to the first
byte cannot tell a second read from a wait in line. Differences the trials did not copy are a
streamed reply and Tenant's own request fields.

**What would settle it:** the server's own cached count. With
`--enable-prompt-tokens-details` on, one `turns/1007` line for the second step gives the
answer.

### Everything that can make a later step read the prompt again

| # | Cause | State on this build |
|---|---|---|
| C1 | A tool loaded in the middle of a task joins the tools array and the tool list in the system message | **Fixed** for kind `vllm`: the array waits for the next task (seen in L4). Still so for every other kind, a vLLM server set up as `openai-compat` included (FT-J) |
| C2 | The profile, the soul or the project notes change in the middle of a task | **Fixed** by TEN-731 (seen in L2) |
| C3 | A conversation over its share of the budget is cut from the front at every step, so the first kept message moves | **Open** (FT-A). Not seen tonight, the tasks were short; measured apart, below |
| C4 | A dropped stream is sent again, up to 3 attempts (`turns/2108`) | As before. Not seen tonight |
| C5 | The forced final answer: `tool_choice: "none"`, then a second try with no tools at all | **Open** (FT-C). The layout was measured; no task got that far |
| C6 | More than eight pictures in a task: each new one turns the oldest into a note, some messages back | **Open** (FT-D). By reading the code |
| C7 | The effort changes between two requests (the router's hint) | **Fixed**: kept off self-hosted kinds |
| C8 | Recalled memory | Not a cause. It is the last message and only moves at the end (seen tonight; `internal/agent/promptgrowth_test.go` holds it) |
| C9 | Another request from the same Tenant: a helper, or a self-improve job, which does not wait for a task | **Open** (FT-F). They read other prompts and do not change this one, but they take the server's time. A helper was seen tonight; the jobs by reading the code |
| C10 | The server dropped the cached blocks | Not likely on the measured server: its cache holds 7.7 M tokens, and it computed and wrote about 8.5 M in the four hours between the two reads below, so the cache takes hours to turn over |
| C11 | The description of `tool_script` is rebuilt at every step from the live tool catalogue (`scriptStubs`), so a tool that joins or leaves in the middle of a task changes the tools array and the system message | **Open** (FT-K). By reading the code |

**Evidence for C3.** Measured on `main` (`092c892`), with 200 messages of 100 tokens each and
a budget whose share for the conversation holds 145 of them. The first step dropped the 55
oldest messages, so the first one kept was number 55 (counting from 0). After two more
messages, the next step dropped 57 and the first kept was number 57. So once a conversation
is over its share, every step moves its start by as many messages as the step added, and the
server reads all of the kept conversation again.

**Which cause bit on 2026-12-21 is not proven by any of this.** It needs that day's log: the
slow task's trace, its `turns/2108` lines, the `truncations` field of `memory/9001` ("working:
dropped"), and the tool calls just before the slow step.

## Question 3: other clients on the server

**The mechanism.** vLLM works in engine steps. Each step gives every running reply one token,
and may also carry a piece of someone's new prompt. A step that carries a large piece takes
longer, and every reply waits for it.

**The counters.** Two reads of the same server process, which had started the evening of
2026-12-22:

| | At the pilot | Four hours later | In between |
|---|--:|--:|--:|
| Requests running / waiting | 5 / 0 | 2 / 1 | |
| Chat requests finished | 10,258 | 11,978 | 1,720 |
| Prompt tokens taken from the cache | 357.7 M | 453.3 M | 95.6 M |
| Prompt tokens computed | 31.1 M | 38.4 M | 7.3 M |
| Requests that computed over 50,000 prompt tokens | 37 | 52 | 15 |
| Requests that computed over 100,000 prompt tokens | 6 | 6 | 0 |
| Engine steps over 8,192 tokens | 834 | 1,042 | 208 |
| Engine steps over 16,384 tokens | 297 | 382 | 85 |
| Mean gap between two tokens of a reply | 0.101 s | 0.103 s | 0.103 s |

The server does get large uncached prompts from its clients, several an hour, and does run
steps that carry a large piece of one. At the speed measured by hand (roughly 2,500 tokens a
second), 50,000 uncached tokens is about 20 seconds of reading.

**Verdict: open, not ruled out.** One four-hour interval gives an average, and an average
hides a slowdown of 60 to 90 seconds. Showing one needs a read every few seconds over a busy
hour, which is more requests than this run was allowed. The counters also do not say which
client sent what: that is in the server's own request log.

## `/tokenize`

For an assistant message that only calls tools, Tenant sent `/tokenize` a request with no
`prompt` field, and the server refused it, once per model step for every such message. The
measured server had refused 20,937 `/tokenize` requests and answered 18,043 at the pilot.
Four hours later it was 26,123 and 21,254. Those extra refusals are most likely clients on
older builds; the counter does not say who they were.

Fixed in this branch: of the 108 `/tokenize` requests in the Tenant runs, **none had an empty
text.** The rest of the cost is still there. Counts are forgotten at every new message, so
the longer the conversation, the more requests a message starts with:

| Task | `/tokenize` requests | Model steps |
|---|--:|--:|
| L1 (with the helper's) | 26 | 10 |
| L1b | 18 | 2 |
| L2 | 24 | 3 |
| L3 | 27 | 1 |
| L4 | 13 | 3 |

## Found on the way: `"vision": "off"` is not read at start

The provider had `"vision": "off"`, yet Tenant sent its picture check at both starts. A run
against a fake server did the same. `buildRouter` makes the first profiles without the
setting; only the paths that rebuild them later (`genProfiles`) copy it. So `off` and `on` in
`config.json` count only after a model switch or a change made in Tenant itself. It is not
new in this branch, and it is not fixed here (FT-L).

## Drafts

Each one becomes a ticket or is dropped.

| Draft | Title | Evidence | Done when |
|---|---|---|---|
| FT-A | A conversation over its budget share is cut from the front at every step, so each step re-reads all of it | C3 and its numbers | The cut is made in steps, down to a lower mark, and held for the task; a test asserts that the start stays |
| FT-B | A new message re-reads from the system message: the order of the tools follows the message, and the skills, the helper and fleet roster, the profile and a second tool list sit above the conversation | **Seen:** L2's first step (two tools swapped places) and L3's (a saved fact). The skills and the roster by reading `Agent.turn` and `buildSystemBlock` | The tool order does not depend on the message when every tool is offered (the smallest part, worth doing first); what changes per message is below the conversation or last in the system message |
| FT-C | The forced final answer can read the whole prompt again | C5 and the two layouts. On the measured server only the second try, without tools, does it; a server that hides the tools on `tool_choice: "none"` does it on the first | The final-answer request keeps the tools array and `tool_choice` as the steps had them |
| FT-D | Past eight pictures, each new one rewrites an older message | C6 | The set of shown pictures changes in batches, not at every step |
| FT-E | Token counts are forgotten at every new message | 27 `/tokenize` requests for a one-step task (L3) | The counts outlive the task, per model; a task start sends only new texts |
| FT-F | Background jobs use the model server while a task runs | C9; the self-improve scheduler pauses only when Tenant has no working model | Jobs wait for a running task, with a limit on the wait |
| FT-G | A slow server and a long prompt look the same: log the time to the first token of each model call | Nothing records it; `turns/1007` needs the server's help; it is why question 1 stays open here | `model/9002` carries the time to the first token, and the cached tokens |
| FT-H | Sharing a vLLM server: what the operator can set | Question 3 | The docs say what a large uncached prompt does to other replies, and name the server's batch-size and priority settings and `--enable-prompt-tokens-details` |
| FT-I | Reasoning effort for the other OpenAI-compatible kinds | Only kind `vllm` was checked against a server and its source | Each kind's own field is checked against its API |
| FT-J | A vLLM server set up as `openai-compat` still loads tools into the array in the middle of a task, and is sent no JSON shape | C1; the gate in `docs/changes/structured-replies.md` | `SelfHostedVLLM` covers it, or the docs say to use kind `vllm` |
| FT-K | The `tool_script` description follows the live tool catalogue at every step | C11 | The note is built once per task, with the tool set |
| FT-L | `"vision"` in `config.json` is ignored until the model is switched | The section above | The first profiles carry the setting; a test starts with `off` and sees no picture check |

## What was not tested

- **The slowdown of question 3** as it happens. It needs an hour of reads every 5 seconds
  (720 reads of `/metrics`, no chat request), with the server owner's word.
- **The second step with the server's own cached count.** It needs a restart of the server.
- **A task long enough to be cut (C3), a dropped stream, a forced final answer, more than
  eight pictures.** None came up.
- **A task that reads real files,** and any other model or server.
