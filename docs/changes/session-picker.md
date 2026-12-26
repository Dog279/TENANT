# Change: reopen a past conversation from the dashboard's Chat

**Tickets:** TEN-738 (TEN-739, TEN-740, TEN-741, TEN-742) · **Status:** implemented and tested; the checks
that need a person are still to do.

## What changed

- **A clear starts a new session.** New conversation and `/clear` give the agent a new session id, so what
  follows goes to its own archive file. Before, one file held everything since Tenant started, and a
  compaction after a clear could summarise the cleared conversation back into the prompt.
- **Each archive line says where its session came from** (`origin`).
- **`archive.SessionIndex`** lists an agent's most recent operator sessions and renames one.
- **`Agent.LoadSession`** rebuilds a session from the archive and keeps writing to it.
- **Conversations**, on the Chat page of `tenant serve`, lists the last 30. One click opens one, and every
  open Chat page follows.

```
GET  /chat?sessions=1         the popup's list
POST /chat/sessions/open      session=<id>
POST /chat/sessions/rename    session=<id>, title=<1 to 80 characters>
```

All three need a signed-in browser. With only the API key the list is empty, and the two posts get a 403
and a Security record.

## A session and its ids

A session is one conversation with one agent. It starts when Tenant starts and again at each clear. A clear
with nothing said writes no file.

There are two ids, and they stay separate:

| Id | Example | Used for |
|---|---|---|
| Session id (`Agent.SessionID`) | `sess_` + 16 random characters | the archive file, compaction, episodes, run records, the route hook, the id a tool sees |
| Conversation id (`Agent.ConversationID`) | 8 random characters | what the pages compare to see that the conversation changed; what `memory_recall` has returned already, so a new or reopened conversation can be given a match again |

With one id, the pages would redraw before a load has made its summary. With two, the id in page markup is
always one the agent made itself, never one read from disk. A load changes the conversation id last, after
the messages are in place.

Session ids are random because they were the clock in hex, and two made close together could be the same.
`SessionID()` falls back to the id in `agent.Config` until the first clear or load. After that the configured
id is only the first session's, so nothing but `New` and `SessionID()` may read it
(`TestSessionID_IsReadThroughTheAccessor`).

### Origins

| `origin` | Who writes it |
|---|---|
| `operator` | the main agent, and every command the operator types |
| `relay` | the Discord and iMessage agents |
| `sub-agent` | a helper |
| `cron` | scheduled jobs name it, but keep no archive today, so nothing is written |
| absent | lines from before this change, and eval runs: the origin is unknown |

`TestSessionOrigin_EveryArchivingAgentNamesIt` fails for a new agent that keeps an archive and names no
origin.

### What a switch resets, and what it leaves

`switchSession` serves both a clear and a load. It replaces the working messages, drops messages that waited
for the agent, the tools kept from earlier turns and the route memory (the pinned route and the token
estimate), and sets the id. The route is reset because it was chosen for the conversation that was left.

These do not follow the id:

- **Approvals for the rest of the session.** A clear keeps them. A load drops them (`OnSessionLoad`, below).
- **The sensitive-data tracker.** What the left session read stays guarded. A load adds the reopened
  session's last 16 tracked results as the newest (`docs/design/infoflow-labels.md`).
- **Helpers, the Python runner and the fleet memory gate** are kept per session and left alone. The new
  session starts without them; a helper still counts toward the limit until it finishes, and the Python
  runner ends after 30 idle minutes.

## The list

`SessionIndex.List` reads the archive folder, not `episodes.db`: that database misses a session with no
finished turn and can show one whose file is gone.

- **Whose:** the last line of the session's newest file is this agent's, and its origin is `operator` or
  absent.
- **Order and "last used":** that line's own time. A privacy rewrite or a restore changes a file's time.
- **Title:** the name it was given, else the title the agent wrote, else the start of its first message, at
  most 80 characters.
- **Messages:** the operator's messages and the answers with text. Tool calls and a judge's nudges are not
  counted.
- **Size:** the tokens that continuing it would send. See below.
- **Left out:** a session with no message of the operator's left, because a load starts at the first one
  and would refuse it.
- **More than one month:** a session in several months' folders is one entry.

A line is judged by its first 512 bytes, where the writer puts the time, the agent, the origin and the role.
A tool result is not decoded: its text is measured in place, up to the model's limit for one (reading 24 MB of
results takes about 14 ms for plain text and 50 ms for text full of escapes, once per file). If those keys are elsewhere the whole line is decoded: slower, never wrong. What was read of a file is
kept in memory until its size or time changes. A file that could not be read is left out of that call and
tried again at the next.

### Tokens to continue (TEN-764)

The figure is the next request if the conversation were opened and continued: the history as `LoadSession`
puts it back, plus the part that is the same for every conversation. `Agent.Continuation`
(`internal/agent/continuation.go`) measures that fixed part once for a list and sizes each row from what the
index recorded of its files (`archive.Replay`). It never calls a model.

- **A count on record.** An assistant line holds the prompt tokens the provider counted for the request that
  made it (`prompt_tokens`). The figure is the newest such count plus the text that came after it, 4 bytes a
  token. The answer is measured by its text, not by the provider's completion tokens, because those include
  reasoning that is not sent again. Two kinds of request leave no count: a sum of several requests (`claude -p`
  with inner steps), and a request made from a summary or shortened results, because a reopened conversation
  starts from the whole record again.
- **No count.** The fixed part plus the text of the messages, the names and arguments of tool calls, and each
  tool result up to the current model's limit, 4 bytes a token. A script's own calls are left out, as they are
  when the conversation is reopened.
- **One that is summarised as it opens** (its size reaches `assemble.CompactionPoint`): the fixed part plus
  what a compaction leaves, the newest exchanges and a summary (`compress.Reopened`), whatever is on record.
- **The open conversation** is not read again, so its figure comes from what the agent holds when that was
  summarised or has no count.
- **The fixed part** is what the last request of this process had besides its messages, while the model and the
  number of tools are the same. Before the first request it is measured from the same prompt pieces, with the
  core tools where tools load on demand, three skills, and as many remembered facts and episodes as a request
  takes.

`TestContinuation_IsWhatTheNextRequestSends` holds the claim: it reads the figure, opens the conversation, runs
a task, and compares with the request the model got.

### A name

A name is one more line in the session's newest file:

```json
{"ts":"<the last line's time>","agent_id":"main","session_id":"sess_…","origin":"operator","role":"system","meta":{"at":"<now>","kind":"session_title","title":"…"}}
```

The archive stays append-only, and `tenant privacy` needs no change: the name leaves the disk with the
session. `ts` is copied from the last line so that the name lands in the right month, the order of the list
does not move, and a forget by date takes the name with the message it was given after. `meta.at` is the real
time. The newest name wins. In the archive an empty one takes the name off again; the page does not accept
an empty one.

### A title the agent writes (TEN-763)

After an operator's task has its answer, the main agent of `tenant serve` and of the terminal app asks the
model for a short title (`internal/agent/titles.go`). The line is the one a name uses, with
`"by":"agent"` and `"messages"`, the number of messages the conversation had. A name always wins over it,
whatever the order of the lines; without a name the newest title is shown.

- **When:** after the first answer, and after 10 more messages than the last title says. `SessionInfo.TitleDue`
  decides. A conversation that lost messages since its title (a forget) is due too. A conversation with a name
  is never due, and an old conversation keeps its first message until it is continued.
- **Opt-in:** `agent.Config.TitlesUntil`, a context whose end stops the calls. Without it no agent asks:
  evals, scheduled jobs, relays, helpers and one-shot commands do not set it
  (`TestSessionTitles_OnlyWhereTheOperatorTalks`). The task must also carry the operator's mark
  (`agent.FromOperator`), so a message sent with the API key gets no title.
- **Which model:** the one that gave the last answer, by itself (`model.WithAnswered`). A fallback chain is not
  used: a title that fails must not move the next message to another provider, or send the text to one that
  has not had it. The built-in `echo` stand-in is not asked.
- **What it reads:** the first message (or the summary, once the conversation was compacted) and the newest
  five messages, each clipped, about 4 KB. No tool results.
- **Beside a task:** never. A task that starts, in any conversation of the agent, cancels the call; so do a clear
  and opening another conversation. The title is asked for again after the next task of its own conversation. A
  call has 30 seconds.
- **The reply** is one line of at most 80 characters: quotes, markdown marks, control and direction characters
  are taken out, and a tool call or nothing at all is no title.
- **Thinking is no title.** A block of thinking at the start of the reply is removed (`toolfmt.Answer`). A reply
  that ended because it was too long (`finish_reason` `length`) gives no title, and neither does one whose text
  is the model's thinking (`GenerateResponse.ThinkingInText`): a vLLM server's `reasoning` field stands in for
  an empty answer, and some tool formats take the marks off a block and leave its text.
- **After a failure** (an error, a timeout, a reply with no title) that conversation is not asked about again
  until it has 10 more messages. This is kept in memory, so a restart forgets it. A cancelled call is not a
  failure. A failure is a debug line in the log.
- **Off:** `"conversation_titles": false` in `config.json`, because a title sends the model server another
  prompt, and a self-hosted server that keeps one prompt cached may then have to read the whole conversation again
  for the next message. The key is on when it is absent. A running Tenant reads it before each title and each
  list, and keeps the last value while the file can't be read or has gone missing. While it is off no model is
  asked, and the list shows names and first messages; titles already written stay in the archive and show again
  when it is on.
- **Forgetting:** `tenant privacy` drops the titles that come after a line it removes in the same file, because
  they may retell it. A name stays, as before.

## Reopening

`LoadSession` runs under the turn lock. It refuses:

- a call not marked as the operator's (`ErrNotOperator`);
- a call while a task or a compaction runs (`ErrSessionBusy`);
- an id this agent has no conversation under (`ErrSessionNotFound`). A line of this agent's with another
  origin counts as that.

The session that is already open is a no-op.

| In the archive | In the working set |
|---|---|
| a message, an answer | the same; a judge's nudge gets its prefix back |
| a tool result | cut again to the current model's limit, its data labels kept |
| a picture | a note that names the saved file; the file is not opened |
| a call a script made, a stop marker, a name | nothing: these never were messages |
| a line that is not JSON | skipped and counted |
| a line over 4 MiB, or a read error | the load fails, the agent stays as it was, `turns/2302` |

**Pairs.** A model server refuses a tool call without its result. `pairToolCalls` leaves exactly one result
per call, in call order, right after the message that made it. A call with no result gets an error that
begins "interrupted:" and says it may or may not have taken effect; dropping the call would hide a possible
side effect. A result with no call is dropped.

**Size.** At most 20,000 messages or 8 MiB are kept. The oldest tool results are shortened first, then the
oldest messages go, but the question of a task that is cut in the middle stays. The session is summarised as
it opens when its size, at 4 bytes a token, reaches the point where the assembler would ask for it
(`assemble.CompactionPoint`), and always when messages were left out. The summary may take two minutes. If it
fails, the session opens without it (`turns/2106`). If messages were left out as well, a note on the first
message says how many and quotes the last request among them.

**`OnSessionLoad`** runs under the turn lock, so it must not call back into the agent: a turn would wait for
a lock its own caller holds, and a clear or another load would be refused. `tenant serve` sets it to
`Broker.DropSessionGrants` of the main broker. A fleet machine's broker never keeps such a grant, so it has
nothing to drop.

`turns/1302` records a reopened session. Nothing records a clear.

## The dashboard

- **Chat is held while a conversation opens.** The agent holds the opened conversation before the pages show
  it. A message sent then would wait for the turn lock and be archived in a conversation its sender does not
  see, for as long as a summary takes. So the coordinator is held (`wsCoordinator.hold`): no page or socket
  starts a task, clears, or opens another one. The alerts bell says "Your agent is opening a conversation".
- **Stop ends an open.** While the archive is read, nothing changes. During the summary, the conversation
  opens without one. The popup shows a Stop beside "Opening", and Chat's Stop buttons are the only taps the
  page that asked takes until the answer is there.
- **One request.** An open may take 150 seconds, and the request moves its own write deadline for that.
- **The id is checked against the list.** An id reaches the agent only when the list holds it now, among its
  first 30.
- **No confirm step.** The conversation that is left stays in the list, so nothing is lost.
- **Every page shows the switch** the way it shows a clear. `internal/dashboard/DESIGN.md` has the details.
- **A rename works while a task runs**, because it does not touch the agent. It takes the lock of the
  agent's archive writer, so an answer saved at the same moment is not lost, and a name that was cut short
  is removed before the next line is written.
- **Images that wait** for the next message are let go, as at a clear. So is one whose `/image` was still
  being read when the conversation changed, and the command says so.
- **`/ack` and `/undo` on Chat** mark the last answer of the open conversation. In the terminal app, and as
  `tenant ack` and `tenant undo`, they still mark the agent's newest answer.
- **New conversation** says that the conversation stays under Conversations, where that list is wired, and
  that the agent may still recall it. `/clear` and `/new` are the same operation; the popup has one button.

### Why only under `tenant serve`

A message typed in the terminal app does not pass the dashboard's coordinator, so the hold cannot cover it.
A load between two steps of `/goal` would move the loop to another conversation, and the terminal's
scrollback would not follow. The terminal app's own dashboard therefore has no Conversations button.

To turn it on there: make the terminal's own turns respect the hold, then set `chats` and `OnSessionLoad` in
`cmd/tenant/commands.go` and change `TestChatSessions_WiredInServeOnly`. That test fails when a file sets
`chats` without `OnSessionLoad`, because a reopened session would then keep the other one's approvals.

## Known limits

Sessions:

- What a left session holds in memory stays until Tenant restarts: up to 16 finished helper records and its
  running ones, a fleet memory gate entry, and one pending route suggestion.
- The origin is per agent, not per message. A message sent with the API key in the operator's session is
  recorded as `operator`.
- One-shot commands (`tenant chat "…"`, `goal`, `review`) are the operator's, so they are listed.
- Session approvals and data labels pass from one conversation to a new one.
- Two Tenants on one data folder can both list, rename and write the same session.

The list:

- After a restart the first call reads the last line of every session file in the months it walks, and all
  of up to 30 sessions (about 1 ms per MB). With fewer than 30 sessions it walks every month on every call.
- It stops at 50,000 files, and at 1 GiB of one file. A line over 4 MiB is not counted.
- A file from before this change that two agents share is not listed when its last line is the other agent's.
- A session with a line over 4 MiB is listed, but does not open. The page points to Logs.
- A session whose own messages were all forgotten is not offered. Its answers stay on disk, for `recall` and
  `tenant privacy`.
- The size is an estimate. It leaves out the next message itself. Which tools, skills and memories a message
  brings is known only when it is sent, so before the first task after a start the fixed part is a typical one.
  A count on record keeps the tools and the tokenizer of its day. In a conversation of more than 2,048 messages
  only the newest are looked at for what a summary would leave.
- A name is lost while its session stays when a forget or retention removes the message it was given after.
- The fact inspector can show an empty `system` row for a name at the end of a session's last turn.
- `tenant privacy sessions` lists by episode and shows no names.

Reopening:

- The model no longer sees the pictures, recent ones included, and is not told that the session was reopened
  or that time has passed.
- A summary, a judge's notes and shortened results are not saved, so each open starts from the raw record.
- "Too large" is an estimate that can run low on dense text.
- The summary reads the session's files a second time. It keeps the newest 8 MiB, but reading a very large
  file takes time; Stop or the two minutes end it.
- A turn stopped before the model answered leaves two user messages in a row, as in a live session.
- A reply whose tool arguments were not valid JSON was never archived, so its error result is dropped.
- Only the last 16 tracked results are guarded, as in a live session. After a load, the reopened session's
  are the newest.
- Pairing assumes one writer. Turns that were interleaved on one agent come back with interrupted results.

The page:

- Chat can be held for up to 150 seconds. The page that asked takes only Stop meanwhile.
- A message or a clear refused during an open says the agent "is still answering".
- Chat shows the last 20 exchanges of the conversation. The popup has 30 rows and no search.
- A popup open on another page keeps its `open` mark and an old name until it is opened again.
- A name cannot be taken off from the page.
- A forget in an older month's file leaves a title that a later month's file holds, until the next title.
- A Tenant from before titles (TEN-763) that reads the archive shows an agent's title as if the person had given
  it.
- A title is written by the model that answered last. After a model switch, that model may not have seen the
  first message of a very long conversation.
- "Beside a task" means the main agent's tasks. A scheduled job, a relay's message and a helper belong to other
  agents, and a title does not wait for them or stop for them. Nor does it stop for `/compact`.
- Thinking that a server returns as plain text, with no marks and not cut short, can't be told from an answer and
  can still become a title.
- The tokens a title costs are in the log (`model/9002`), not in the usage figures, like a summary's.
- The open conversation is not in the list until it has a message.
- The API key is also the sign-in key, so whoever holds it can sign in and is then the operator.
- `serveOnce` cannot be built in a test, so its two lines (`chats`, `OnSessionLoad`) are held by a scan of the
  source, not by behaviour.
- Headless Chrome hides a second tab, so the two-page test uses a second window that a script drives.

## Checks against real data

Both skip unless their variables are set.

`TestSessions_RealArchive` compares the list with a plain reading of every listed file. It only reads, but
use a copy of the data folder:

```sh
TENANT_LIVE_ARCHIVE=<data folder> go test ./internal/memory/archive -run TestSessions_RealArchive -count=1 -v -timeout 30m
```

`TENANT_LIVE_ARCHIVE_AGENT` names another agent than `main`.

`TestLoadSession_LiveModel` reopens three sessions (with a tool call, cut off, and compacted) and asks a real
model server to continue each. It makes about 15 small requests:

```sh
TENANT_LIVE_MODEL_URL=<address, without /v1> TENANT_LIVE_MODEL=<name> \
  go test ./internal/agent -run TestLoadSession_LiveModel -count=1 -v -timeout 20m
```

`TENANT_LIVE_MODEL_TOOL_FORMAT` defaults to `openai`.
