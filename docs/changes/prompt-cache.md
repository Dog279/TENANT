# Change: the top of the prompt holds still during a task (TEN-731, TEN-732)

A self-hosted model server keeps what it has read of a prompt and reuses it for the next
request, but only up to the first byte that differs. A change near the top of the prompt
makes the server read everything after it again: on a long task, the whole conversation.

## The order of the prompt

`buildSystemBlock` (`internal/memory/assemble`) writes the system message in this order:

1. the soul
2. the user profile
3. the project notes
4. the operating rules, with the skills section at their end
5. the tool list
6. the goal header, taken from the latest summary

The conversation follows. Recalled memory, when there is any, is the last message.

So a new user profile costs everything after the soul: the rules, the tools and every
message. A new message at the end costs only itself.

## What is read once per task

| Part | Read |
|---|---|
| Soul, user profile, project notes, goal header | Once, when the task starts (`Agent.promptTop`) |
| Operating rules and skills | Once, before the first step |
| The set of tools offered | Once, before the first step; the exceptions are under "Known limits" |
| The conversation | At every step; it grows at the end |
| Recalled memory | Placed at every step |

The soul, the profile and the notes used to be read at every step. The profile job (every 15 minutes), a fact
the agent saved with `memory`, a soul edit or a reflection pass could change them in the
middle of a task. Such a change now shows from the next task. A saved fact is still in the
conversation at once, as the tool call and its result. No text the model reads changed, only
when it is read. Holding a `*soul.Soul` is safe because `soul.Live.Edit` copies before it
changes anything.

Recalled memory is always the last message, so it moves at each step: a request starts with
all of the one before it except that message. `internal/agent/promptgrowth_test.go` holds
this rule for a task's requests.

## The cached-token count

`model.Usage` has two fields for it:

- `CachedTokens`: how many of the prompt's tokens the server took from its cache.
  `PromptTokens` is still the whole prompt, the cached part included.
- `CacheReported`: whether the server says anything about its cache. When it is false,
  `CachedTokens` is 0 and means nothing.

They are two fields because "0 of N" on every step of a server that never reports would read
as a lost cache.

- **The `vllm` backend** reads `usage.prompt_tokens_details.cached_tokens`. vLLM sends it
  when started with `--enable-prompt-tokens-details`. Some releases leave the field out when
  nothing was cached, which is exactly the step worth seeing. So the backend remembers that
  its server has reported once (`cacheSeen`), and from then on a reply without the field
  counts as 0, reported.
- **The clamp.** The count comes from outside, so it is held between 0 and `PromptTokens`.
- **Another shape.** `prompt_tokens_details` is decoded apart from the reply. When it is not
  the expected shape, it counts as left out, and the reply is kept.
- **The `claudecode` backend** passes on the cache-read count it already parsed. Each step is a
  new run of the claude CLI, and with a picture that run can make several model calls, whose
  figures are added up. A low number there is not by itself a sign of a lost cache.
- **The `anthropic` backend** reports nothing, because it requests no caching. Requesting it
  would change what a call costs, which is a decision of its own.

Each model step whose server reports writes one `turns/1007` line. It is written in
`Agent.plan`, for two reasons: every step's model call passes through it, and `Agent.turn` is
over the function-length limit and may not grow. Two effects follow:

- A reply dropped because a message was folded in right after it keeps its line. The call
  happened.
- The forced final answer does not go through `plan`, so it has no line.

## Known limits

| Limit | What it means | What would lift it |
|---|---|---|
| The held text is as old as the task | An hours-long task runs on the soul and profile it started with | A refresh after a mid-task compaction |
| Only the middle of a task is covered | A new task can still change the skills, the tool set, the goal header and the held texts, and is then read again from there | Moving what changes further down the prompt |
| Some changes inside a task remain | A compaction; the oldest messages leaving the budget; an old image replaced by a note; a tool loaded mid-task on a hosted model; the last try for a final answer, sent without tools; a tool that joins the catalogue, which changes `tool_script`'s description | A fix for each |
| The line needs the server's help | None from a vLLM server started without the flag, from a version that never fills the field, or from `anthropic` | Logging the time to the first token of each call |
| "Reported" is remembered per backend instance | Behind a proxy that mixes servers, a reply from one that does not report reads as 0 cached | Keeping the flag per server |
| No alarm, and not everywhere | A lost cache is a low number on an info line. The terminal feed, the Chat page and `usage.db` do not show it | A warning, and the count on the agent's events |
