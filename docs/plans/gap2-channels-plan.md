# GAP-2 Channels: Telegram, Slack, and delivery to any channel (TEN-494)

Status: plan, written 2026-10-23 from the code as it was then (`main` f3664d3, a commit of the
private history before the public repository); reviewed the same day by GLM (glm-5.3-flash, 17
findings, 15 adopted, see the Review section). Brought into this repository on 2026-12-13 for the
reach round (TEN-666), where PR 1 below is Batch B. The owner decided D1, D2, D5 and D7 on
2026-12-13, as recommended; D3, D4 and D6 (Slack) are open. PR 1 (TEN-525, TEN-526, TEN-527) was
built on 2026-12-13; where it departs from this plan it says so below, under "As built". PR 2
(Slack) is not started.

## As built (PR 1)

- **The seam** is smaller than §1: the relay, approver and manager were parameterized rather than
  re-typed. A `relayChannel` (`cmd/tenant/relaychannel.go`) carries the name, label, slash
  command, message limit, plain-text cards, file cap, discovery mode, exec locks and events; its
  zero value is Discord. `discordApprover` became `cardApprover` over `cardIO` (was `discordIO`),
  `discordRelayManager` became `relayManager` over a two-method `relayDriver`. A channel's
  messages, clicks and buttons travel in the Discord plugin's shapes, translated at Telegram's
  edge.
- **The Telegram cursor** is the relay's existing per-chat message-id cursor, one file per bot
  (`<data>/telegram-<bot id>-cursor.json`: a private chat's id is the user's for every bot, its
  message ids the bot's own), not a persisted `update_id` offset: Telegram itself holds an
  update until a later poll confirms it, and the poll confirms a batch only after the relay took
  it, so a crash replays and the cursor routes each message once.
- **Chunking** is at 2,048 runes, not 4,096: Telegram counts UTF-16 units and the relay counts
  runes, so half the cap cannot overrun it.
- **`/start` (D7)** needs the relay running with no operator: a Telegram relay may be turned on
  without one, drives nobody, and answers `/start` with the sender's id. Setting the operator
  restarts a running relay (Discord's too), which closes the window at once.
- **`telegram_send_message`** sends to the operator's chat only; it takes no chat id.
- **HTTP 409** stops the relay (a fatal stop, status "token in use elsewhere") rather than polling
  on, which would split the updates with the other client.
- **A webhook run's** summary is not delivered, only its line: it stays on the machine.
- **`deliver`** is `cmd/tenant/deliver.go`; the cron engine's notifier now passes the run record,
  so the channel gets the run line and the job's summary while the feed keeps the line only.

## The problem

From the 2026-10-02 competitive review: **messaging channels, Tenant 3.7 vs OpenClaw 10 / Hermes 9.**
Tenant reaches the operator over Discord DMs and iMessage, plus the local TUI and dashboard. There is
no Telegram or Slack, and no channel-agnostic way to deliver a result: a cron run's outcome is one
line on the system feed (`cronEngine.SetNotify(pushSys)` in `serve.go`), a `/goal` outcome is a feed
line too, and the only way a job's answer reaches a phone is the job calling `discord_send_message`.

The ticket's target: Telegram and Slack pass the same relay and approval-card tests as Discord, and a
cron job can deliver to any configured channel. Re-score target ≥ 6.

## What exists, and what is reused

The Discord relay and the iMessage responder already define the shape. Everything below is in
`cmd/tenant` (package main) unless noted; sizes are what the seam generalizes, about 3,200 lines plus
1,500 of tests.

| Piece | Where | Generic or Discord-only |
|---|---|---|
| The turn loop: accept, rate limit, ingest, one active turn, interject when busy, stop keyword, deliver chunked, interrupted-turn record | `discordrelay.go` `relay` | generic (chat id and message limit are the only parameters) |
| Inbound handling: gateway events, catch-up by snowflake cursor, mention stripping, interactions | `discordrelay.go` | Discord-only |
| The approval card: nonce, pending map, post, expire, freeze in place, text fallback `APPROVE-<nonce>`, timeout, origin-scoped decision | `discordapprove.go` `discordApprover` | generic behind `discordIO` (7 methods, 3 are Discord-specific interaction ACKs) |
| The manager: enable/disable live, reconfigure, status, exec lock, per-category perms, approval timeout, `NotifyOperator` | `discordmgr.go` `discordRelayManager` | generic |
| Attachments into `<data>/relay-inbox/` with a CDN host allowlist, size caps and retention | `discordingest.go` `attachmentIngestor` | generic except `isDiscordCDNHost` |
| Exec surface and offsite lock stamps | `execprofiles.go` (`surfaceDiscord`), `discordconfirm.go` (`withOffsiteLock`) | generic |
| Text approvals (`Y <nonce>` from the operator handle) | `imessageconfirm.go` `imessageApprover` | generic; the fallback for a channel without buttons |
| WebSocket client over `github.com/gobwas/ws` (dial, text frames, close codes, control frames) | `internal/plugins/discord/gateway.go` `gobwasConn`, `dialer` | generic; unexported |
| Config | `config.Relay` (Discord), `config.IMessage` | `Relay`'s shape is the channel shape |
| Operator surfaces | `/relay …`, `/imessage …` (`internal/tui/cmd_approvals.go`), dashboard **Access** (`internal/dashboard/access.go` `AccessControl`) | per-channel methods today |
| Tests | `TestRelay_*`, `TestApprover_*`, `TestIMessageResponder_*`, `TestIMessageApprover_*` | the matrix every new channel must pass |

No new Go module is needed: Telegram is `net/http`, Slack Socket Mode is `gobwas/ws`, which the
Discord gateway and the dashboard already use.

## Design

### 1. The seam, extracted while adding Telegram

Three generic types in `cmd/tenant`, each the existing Discord type with the Discord parts moved out
behind a small interface. Same package, no exports, no new module. Discord is re-wired onto them in
the same commit. The invariant is Discord's *behaviour*: every existing test keeps its assertions,
mechanical renames of constructors and types are allowed, and the review reads the test diff
separately from the production diff.

- **`chanRelay`** is today's `relay`: `start`, `finish`, `stopActive`, `deliver`, `reply`, the rate
  limiter, ingest, the stop keyword and the interrupted record, parameterized by the channel name
  (for the exec surface, the approval origin and the record) and a `chanSender` with `Send(ctx, chat,
  text)` and a message limit (Discord 2,000, Telegram 4,096, Slack 4,000). `discordrelay.go` keeps
  `handleInbound`, `catchUp`, the cursor and `handleInteraction`, and calls into `chanRelay`.
- **`cardApprover`** is today's `discordApprover` over a `cardIO` with three methods: `PostCard(ctx,
  chat, text, nonce) (cardID string, err error)`, `Freeze(ctx, chat, cardID, verdictText string) error`
  (rewrite in place, buttons disabled), and `Post(ctx, chat, text) error` for the plain-text fallback.
  Nonce generation, the pending map, expiry, the timeout, `approval.DecidedBy` and the text-reply
  parser stay shared. Discord's adapter keeps its v2-then-legacy card fallback and ephemeral ACKs
  inside its own `cardIO`.
- **`channelManager`** is today's `discordRelayManager` over a `channelDriver`: `Start(ctx, cfg)
  (stop func(), err error)`, `Send(ctx, chat, text) error`, and `OpenDM(ctx, userID) (chatID string,
  err error)`, because on every platform a user id is not a place to post: Discord's manager already
  resolves the operator's DM with `svc.OpenDM` and caches it, Slack needs `conversations.open`, and
  Telegram's private chat id equals the user id. Enable/disable live, reconfigure, status, exec lock,
  permissions, approval timeout and `NotifyOperator` (resolve once, cache, send) are written once.

The nonce is 6 base32 characters (`genNonce`, 30 bits): not a secret on its own, safe because it is
single-use, expires with the card, and a click from anyone but the operator is ignored before the
nonce is even looked at. The pending set is in memory, as today: after a restart an old card's
buttons fail closed ("That button isn't active anymore"). `approve:<nonce>` fits Telegram's 64-byte
`callback_data` and Slack's `value` with room to spare.

### 2. Configuration, surfaces, secrets

- `config.Channel` is the shape every channel shares, and `Relay` becomes `Channel` plus Discord's
  one extra field, embedded so Discord's JSON does not change:

```go
type Channel struct {
    Enabled         bool              `json:"enabled,omitempty"`
    OperatorID      string            `json:"operator_id,omitempty"`      // the one user whose messages drive the agent
    AllowExec       bool              `json:"allow_exec,omitempty"`       // false: exec/write/destructive/sandbox/send refused offsite
    Permissions     map[string]string `json:"permissions,omitempty"`      // per-category ask|allow|deny; empty = ask
    KnownCategories []string          `json:"known_categories,omitempty"`
    ApprovalTimeout string            `json:"approval_timeout,omitempty"` // "" = 10m
}

type Relay struct {
    Channel
    CardStyle string `json:"card_style,omitempty"` // Discord only
}
```

  `Launch.Relay` keeps its name and key for Discord (no migration); the new keys `telegram` and
  `slack` are `Channel`. Permissions and known categories mean exactly what they mean for Discord.
- Exec surfaces `telegram` and `slack` join `execSurfaces` in `execprofiles.go`; approval origins
  `"telegram"` and `"slack"`; source quotas and the turn gate treat them as `relay` turns
  (`agent.RouteSurfaceRelay`, as Discord does).
- Secrets live in `credentials.json` like Discord's: `skill:telegram:token`, `skill:slack:bot_token`,
  `skill:slack:app_token`; env `TELEGRAM_BOT_TOKEN`, `SLACK_BOT_TOKEN`, `SLACK_APP_TOKEN`; flags
  `--telegram-bot-token`, `--slack-bot-token`, `--slack-app-token`. Two plugin descriptors,
  `plugin_telegram.go` and `plugin_slack.go`, modelled on `plugin_discord.go`: `Configure` kind,
  `SetupOrder` after Discord, a doctor check that the token answers (`getMe`, `auth.test`), and the
  send tools `telegram_send_message` and `slack_send_message`, both category `send`.

### 3. Telegram (`internal/plugins/telegram`)

Bot API over `net/http`, no webhook, so nothing is exposed to the internet.

- **Inbound:** `getUpdates` long-poll (`timeout=50`, `offset`, `allowed_updates=["message",
  "callback_query"]`), private chats only. No `http.Client` timeout, which would cut every poll at
  the deadline; each request gets its own context a few seconds longer than the poll timeout, and the
  poll timeout is a constructor parameter so tests poll in milliseconds. HTTP 409 means another client
  is polling the same token (a second Tenant, a dev checkout): it is a distinct manager status, "token
  in use elsewhere", not a silent dead relay. The operator is a numeric Telegram user id
  (`telegram.operator_id`); messages from anyone else are ignored and logged once per sender per hour.
  `/start` from an unknown user replies with that user's id and the one command to allow it only
  while `telegram.operator_id` is empty in `config.json` (D7); a channel that is merely switched off
  does not reopen that window, and once an operator is set strangers get nothing. The offset is the
  cursor, persisted in `<data>/telegram-cursor.json` *after* an update is accepted (ingested or routed),
  never before, so a crash replays rather than drops; a replayed `update_id` is deduplicated the way
  `accept` deduplicates Discord's snowflakes. At-least-once, stated in the doc. DMs sent while Tenant
  was down are routed oldest first on restart.
- **Attachments:** `photo` (largest size) and `document` go through `getFile` and
  `https://api.telegram.org/file/bot<token>/<path>` into the same `attachmentIngestor`, with
  `api.telegram.org` as the allowed host and the cap clamped to **20 MB**, the Bot API's own `getFile`
  ceiling (the ingestor's 100 MiB is Discord's). That URL carries the bot token: it is never logged,
  and a download error is wrapped without it (Go's `url.Error` would print it). Types and
  `relay_inbox` retention are the shared ones, and a picture reaches a model that can see (TEN-493).
- **Outbound:** `sendMessage` chunked at 4,096; plain text, no Markdown parse mode (the agent's
  answers contain code and underscores that Telegram's Markdown rejects).
- **Approvals:** an inline keyboard with **Approve** and **Deny** (`callback_data` `approve:<nonce>`
  / `deny:<nonce>`). A `callback_query` is answered at once (`answerCallbackQuery`) and only counts
  from the operator's id; `Freeze` is `editMessageText` with the verdict and an explicit empty keyboard
  (`reply_markup: {"inline_keyboard": []}`). Every rejected callback, whoever sent it and whatever the
  nonce, gets the same generic `answerCallbackQuery` text, so a callback is never a nonce oracle. The
  text fallback `APPROVE-<nonce>` is the shared one.
- **Rate and errors:** the shared per-user rate limiter; HTTP 429 honours `retry_after`; a dead
  token surfaces through the manager status, the doctor, and a feed line, like the Discord relay.

### 4. Slack (`internal/plugins/slack`)

Socket Mode, so again nothing is exposed: the bot dials out.

- **Connection:** `POST apps.connections.open` with the app-level token (`connections:write`) returns
  a `wss://` URL; the client is the Discord gateway's `gobwasConn` and `dialer`, moved to
  `internal/wsconn` (D6). Envelopes: `hello`, `events_api`, `interactive`, `disconnect`. Every
  envelope is acknowledged with `{"envelope_id": …}` before it is processed (Slack retries after 3 s
  otherwise); `disconnect` with `refresh_requested` reconnects with the gateway's jittered backoff;
  `apps.connections.open` is rate-limited, so the backoff keeps a floor and a 429 there is honoured.
- **Inbound:** `message` events in DMs (`channel_type: im`) and `app_mention` in channels the bot was
  invited to. The operator is a Slack user id (`U…`), which is not a channel: the driver's `OpenDM`
  is `conversations.open` with the bot token, resolved once and cached, and `NotifyOperator` and
  every approval card post there. The bot's own messages and edits (`subtype`) are ignored. A mention from someone other than the operator is logged and not answered (D4). A
  channel mention is answered in its thread (`thread_ts`); a DM in the DM.
- **Attachments:** `files` on the event, downloaded from `url_private_download` with the bot token
  as a bearer, into the same inbox under the same rules.
- **Outbound:** `chat.postMessage` with the bot token, chunked at 4,000 (Slack allows more, phones
  don't), `mrkdwn` off.
- **Approvals:** always in the operator's DM, whatever channel the turn started in; a turn started
  by a channel mention gets one line in its thread, "approval sent to your DM", so nonce, action and
  verdict never appear in a shared channel. The card is a Block Kit `section` with the card text and
  an `actions` block with two buttons (`action_id` `approve` / `deny`, `value` the nonce). The `interactive` envelope's `block_actions`
  payload names the user; only the operator counts; `Freeze` is `chat.update` with the verdict and
  no actions block. Text fallback as above.
- **Scopes to document:** app-level `connections:write`; bot `chat:write`, `im:history`, `im:read`,
  `im:write`, `app_mentions:read`, `files:read`. Event subscriptions `message.im`, `app_mention`.

### 5. Delivery to any channel: `deliver`

One top-level `config.json` key, `"deliver": "feed" | "discord" | "telegram" | "slack"` (default
`feed`), read live (D2). `serve.go` builds an `operatorChannels` registry from the channel managers
and a `deliverTo(text)` that always writes the feed line and additionally calls the configured
manager's `NotifyOperator` when it is running and has an operator. `deliverTo` is the only caller of
`NotifyOperator` for these sinks, so nothing can be sent twice, and a test says so. It replaces
`pushSys` as the sink for exactly the ticket's two:

- cron: `cronEngine.SetNotify` gets the run line plus the run's summary, chunked by the channel;
- `/goal`: the outcome line.

Not in v1: iMessage as a target (the responder sends by chat GUID, which exists only after the
operator has texted; a handle-to-chat resolver is Mac-only work the ticket does not ask for), and
log alerts or remote-MCP re-auth notices (alerts keep their `discord` action; a generic `operator`
action is a follow-up ticket).

`/deliver [channel]` in the TUI, a select on the dashboard **Access** page, and `tenant` CLI parity
through the existing config commands. A channel that is off or has no operator is refused at set
time with the reason. Per-job or per-goal overrides are out of scope until asked.

### 6. Operator surfaces

- Slash commands `/telegram` and `/slack` with the `/relay` rows (`status`, `on|off`, `allow <id>`,
  `exec on|off`, `timeout`, `permissions`), one implementation parameterized by channel name; `/relay`
  keeps its name for Discord. Plus `/deliver`.
- Dashboard **Access**: `AccessView` gains `Channels []ChannelView` and `AccessControl` gains
  `SetChannelEnabled`, `SetChannelOperator`, `SetChannelExec`, `SetChannelPermission` taking the
  channel name; the Discord methods stay and call the generic ones. The page renders one section per
  configured channel from one template, and the `deliver` select.
- Setup: the two plugins appear in `tenant setup` through `SetupOrder`, like Discord; `/configure
  telegram` and `/configure slack` paste the tokens and set the operator.

### 7. Security

Everything the Discord relay enforces, per channel: deny-by-default (no operator, nobody drives);
only the operator's button counts, checked against the platform's user id, never the display name;
nonces single-use and unguessable; the offsite lock stamp so a local "allow" never leaks offsite;
`allow_exec` false by default with the same five locked categories; the per-channel exec surface and
`exec_profiles`; the per-user rate limiter; the inbox host allowlist, size caps and retention; tokens
in `credentials.json` only. Neither channel opens a listening port, and none may later: an HTTP ingress for Slack events or a
Telegram webhook would need request-signature verification (`X-Slack-Signature`, the webhook secret
token) that Socket Mode and long-polling make unnecessary; the plan forbids adding one without it.
Slack's app token is used for `apps.connections.open` only and never sent anywhere else; Telegram's
bot token never appears in a log line or an error.

### 8. Tests

- The Discord suite (`TestRelay_*`, `TestApprover_*`, `TestRelayManager_*`, `TestDiscordCatchUp`)
  passes unchanged after the seam commit.
- Each new channel ports the matrix against fakes (`httptest` servers for the Bot API and the Slack
  Web API, a scripted frame connection for Socket Mode as `gateway_test.go` does): operator DM drives
  a turn and gets the answer; a stranger is ignored; stop keyword; button approve, deny, timeout,
  expiry freezes the card, stale button, text fallback, stacked correlation, only the operator's
  click counts, a stranger's callback gets the generic answer; attachment ingest and rejection (a
  21 MB Telegram file is refused before download); cursor catch-up and a replayed `update_id`
  routed once (Telegram); HTTP 409 shows as "token in use elsewhere"; `conversations.open` resolved
  once and cached, a channel-mention turn's card lands in the DM, reconnect on `disconnect` (Slack);
  rate limit; `NotifyOperator`.
- `deliver`: fan-out to feed plus channel, refused when the channel is off, cron and goal lines
  arrive exactly once.
- `wsconn` keeps the gateway's unit and fuzz tests.

### 9. Documentation (findtime-net, same PR, per CLAUDE.md)

| Page | Change |
|---|---|
| `dashboard/access.md` | title "Access: Discord, Telegram, Slack & iMessage"; a section per channel with its slash rows, JSON and key table; `deliver`; the "which surface decides what" table gains two columns |
| `reference/config.md` | `telegram`, `slack`, `deliver` |
| `reference/environment.md` | `TELEGRAM_BOT_TOKEN`, `SLACK_BOT_TOKEN`, `SLACK_APP_TOKEN` |
| `reference/slash-commands.md` | `/telegram`, `/slack`, `/deliver` |
| `reference/settings.md` | exec surfaces `telegram` and `slack` |
| `mcp/built-in-tools.md`, `mcp/integrations.md` | the two plugins and their send tools; Slack scopes and app setup; BotFather steps |
| `dashboard/cron.md` | results go where `deliver` points; the feed always keeps the line |
| `dashboard/pages.md`, `first-launch/setup-wizard.md` | the Access sections and the setup steps |
| `setup/directories.md` | `telegram-cursor.json`; the inbox already documented |

Plus `CHANGELOG.md`, README if channels are listed there, and docfacts from a clean worktree.

## Work breakdown

Two PRs (D3). Each commit below is one reviewable step; the PR is the piece of work.

**PR 1: the channel seam, Telegram, and `deliver`**

1. Seam: `chanRelay`, `cardApprover`, `channelManager`; Discord re-wired; Discord tests green. The
   largest commit and the only risky one, so it goes first and alone.
2. `config.Channel`, `telegram` key, surfaces, origins, credentials, flags, the `telegram` plugin
   descriptor and configure flow.
3. `internal/plugins/telegram`: client, long-poll, attachments, inline keyboard, with fakes.
4. The Telegram relay on the seam, `/telegram`, the Access section, `/configure telegram`.
5. `deliver`: registry, config key, `/deliver`, dashboard select, the cron and goal sinks, the
   no-double-send test.
6. Docs, CHANGELOG, docfacts.

**PR 2: Slack**

7. `internal/wsconn` extracted from the Discord gateway (tests moved with it).
8. `internal/plugins/slack`: Socket Mode client, Web API calls, Block Kit cards, with scripted frames.
9. The Slack relay on the seam, `/slack`, the Access section, configure flow, docs, CHANGELOG,
   docfacts.

Jira: four Tasks under TEN-494, filed 2026-10-23: TEN-525 seam (T1), TEN-526 Telegram (T2), TEN-527
deliver (T3), TEN-528 Slack (T4). Review: a GLM adversarial pass on this plan (glm-5.3-flash on the
operator's own vLLM server), then a review of PR 1's diff before it opens.

## Review (GLM, 2026-10-23)

glm-5.3-flash reviewed this plan adversarially (17 numbered findings) and then a debate round on the
author's resolutions. Adopted above: Slack user ids are not channels (`conversations.open`, the
driver's `OpenDM`); Telegram's 20 MB `getFile` ceiling and the token in its download URL; offset
persisted after acceptance with `update_id` dedupe; HTTP 409 as a distinct status; no client-level
timeout on a long-poll; approval cards always in the operator's DM; `deliverTo` as the single caller
of `NotifyOperator`; the seam invariant stated as behaviour; the `/start` window tied to an empty
`operator_id`, generic answers to rejected callbacks; the explicit empty keyboard; the backoff floor
on `apps.connections.open`; no HTTP ingress without signature verification; the poll timeout as a
test parameter; the literal `Channel` struct. Resolved differently: iMessage is cut from `deliver` v1
rather than given a handle resolver; the nonce keeps its 6 characters with its properties stated
honestly and no persisted pending set; alerts and re-auth notices leave `deliver` v1 for a follow-up.
GLM's own answers to D1 to D7 matched the recommendations below.

## Done when (the ticket's bar)

Telegram and Slack pass the relay and approval-card matrix; a cron job delivers to any configured
channel; the Discord relay behaves exactly as before. Re-score target ≥ 6.

## Out of scope

WhatsApp, Signal, Matrix, voice, email-as-inbound; Telegram groups and webhooks; Slack slash
commands and the HTTP Events API; per-job `deliver` overrides; reading channel history as a tool.

## Decisions

D1, D2, D5 and D7 were decided by the owner on 2026-12-13, each as recommended (recorded on TEN-494).
D3, D4 and D6 concern Slack (PR 2) and are still open.

- **D1. Who may drive a channel. Decided: one `operator_id` per channel.** Recommend Discord's
  model for both: one `operator_id` per channel, nobody else, in v1. The alternative is iMessage's `allow_from` plus `operator`, which adds a
  second allowlist surface and the "can chat but not approve" rule to two more channels.
- **D2. `deliver` scope. Decided: one global key, the feed keeps a copy.** Recommend one global key with the feed always keeping a copy. The
  alternative is per-feature keys (`cron.deliver`, `goal.deliver`), more knobs for the same first
  need.
- **D3. PR split (open).** Recommend two PRs as above. One PR would be about 6,000 lines with the seam
  refactor and two transports in a single review.
- **D4. Non-operator mentions in Slack channels (open).** Recommend ignore and log, no reply. The
  alternative, an "only the operator can drive me" reply, is friendlier and noisier in a shared channel.
- **D5. Config naming. Decided: keep `relay`, add `telegram`.** Recommend keeping `relay` for Discord and adding `telegram` and `slack`. A
  rename to `channels.{discord,telegram,slack}` reads better and costs a migration plus every doc and
  command that says `relay`.
- **D6. The WebSocket client (open).** Recommend moving the gateway's `gobwasConn` and `dialer` to
  `internal/wsconn` for Slack to share; the alternative copies about 70 lines.
- **D7. Finding your Telegram id. Decided: `/start` answers only while no operator is set.** Recommend the bot answers `/start` from anyone with their numeric
  id only while no operator is set, then goes silent to strangers. The alternative sends people to a
  third-party "userinfo" bot.
