# Dashboard design guide

How the web dashboard looks, talks and behaves (TEN-211). Every page follows it; `ui_test.go` and `ui_browser_test.go` enforce what can be checked. The shared pieces live in `ui.go`, `templates/ui.html` and the `TEN-211 design system` block of `templates/styles.css`.

## 1. Who it's for

The operator is not a developer. They run Tenant on a home computer or a Windows server, and they open the dashboard on a laptop or a phone to answer five questions. Each question has a page that answers it, and the alerts bell at the top right of every page counts the urgent ones: one click shows them.

| Question | Where it's answered |
|---|---|
| Is my agent healthy? | Overview, Logs; the alerts bell (busy, waiting) |
| What has it learned, and is it getting better? | Memory, Skills, Quality, Research |
| What can it do, and who can reach it? | Tools, Sub-agents, Remote services, Fleet, Integrations, Access |
| Is anything waiting for my OK? | Approvals & safety; the red count on the alerts bell on every page, with "N actions are waiting for your OK" behind it |
| Can I change this safely? | The confirm step and its consequence line (§5) |

## 2. Voice

- Say what happens, to whom, in everyday words. "Your agent can no longer use X", not "Provider removed".
- The consequence comes before the action: the confirm step says what changes, then offers "Yes, …".
- Say "the computer running Tenant", "your agent", "your main model", "sub-agent", "instructions", "step".
- Name safety categories by their title (`PermissionInfo.Title`, from `approval.CategoryPlain`): Run commands, Change files, Irreversible actions, Act on websites, Send messages, Share private data, Connect remote services, Leave the sandbox.
- A page's title is its nav label.
- No uppercase warnings, no emoji status markers. Use a pill (`.risk`, `.on-tag`, `.tag-new`) instead.
- **A page does not explain itself (TEN-569).** No footnote, no note under a form that says what the form does, no subtitle after a card's heading, no sentence about how the page works. Show the state, put the action as a button in the row it acts on, and grey a button out where it does not apply instead of saying why. What stays: warnings and banners; the one line under a setting that says what the setting does; what a confirm step says will happen; an empty or off state, as one sentence. A caution that belongs to an action goes in that action's confirm step (trusting a skill carries "something your agent read could have told it to save this skill" there). The runbooks and the website are where things are explained.

**Banned on pages** (checked on templates and on rendered pages by `TestTemplates_PlainLanguage` and `TestRendered_PlainLanguage`; the Logs page's filter language is exempt, and so are the log records it shows as written, "Sub-agent …" and "cron-exec turned on" included: they are the record, not the page's words. The page's own labels around them follow this list):

| Don't say | Say |
|---|---|
| soul | personality, instructions |
| compaction, working set | summaries |
| superseded | replaced |
| turn | message, conversation, step; on Overview, where they are counted, a task |
| posture, Read-only / Allow-send | Tools that change things: All off / All on (Overview: What it may do: Look only / Change things) |
| gated | asks you first |
| cron, cron-exec | scheduled jobs; "Scheduled jobs may make changes" |
| allowlist, handles | who can message your agent; phone numbers or emails |
| exec, exec mode | run commands; "Let Discord messages make changes" |
| egress | Share private data |
| mcp, toolmux | remote services, tools |
| planner, helper, wiki | your main model, sub-agent, your agent's notes |
| broker, episodic, cycle, wave, SSE, CSRF, bearer, credentials.json | say what it does for the operator, or leave it out |
| slash commands, backticked commands | a button, or a plain instruction |

One exception (TEN-737): Chat's message box takes slash commands, and the list over it, `/help` and Chat's own answers name them. No other page shows one.

Error text follows the same voice (§6): a control's raw error never reaches a page.

## 3. Palette

Light and dark (TEN-547). The colours come from Web Awesome 3 (`templates/wa.css`, vendored: the default theme, native styles and utilities, free and MIT). `theme.js` puts `wa-dark` on `<html>`: the computer's setting until the operator picks one with the button at the top right, beside the alerts bell, which is kept in the browser. The button shows the scheme in use: a sun while the page is light, a moon while it is dark. `styles.css` keeps its token names and maps each to a Web Awesome token, so a rule never names a hex colour:

| Token | Web Awesome token | Use |
|---|---|---|
| `--bg`, `--card2` | `--wa-color-surface-lowered` | the page, inset boxes, the table heads |
| `--card` | `--wa-color-surface-default` | cards, the sidebar, the header, the confirm box |
| `--line`, `--line2`, `--line3` | surface border, neutral border, a lighter mix | borders and row rules |
| `--fg` | `--wa-color-text-normal` | body text |
| `--dim`, `--label` | `--wa-color-text-quiet` | secondary text, small uppercase labels |
| `--cyan` | `--wa-color-brand-on-quiet` | links and brand-coloured text (the name is historical) |
| `--brand`, `--on-brand`, `--brand-quiet` | brand fill loud, brand on loud, brand fill quiet | the primary button, the logo, the current page |
| `--green` | `--wa-color-success-on-quiet` | on, ok, success |
| `--amber` | `--wa-color-warning-on-quiet` | needs you: waiting, busy, new |
| `--red` | `--wa-color-danger-on-quiet` | error, destructive |

The "on-quiet" tokens are Web Awesome's text-on-surface colours, which meet WCAG AA in both schemes. Tints (a banner's border and background) are `color-mix()` of these. Our rules in `styles.css` are unlayered, so they win over wa.css, whose rules are all in `@layer`. Don't edit wa.css: regenerate it from the npm package (its header says how).

A browser or an extension that darkens every site must leave the page alone, since it has its own dark: `:root{color-scheme:only light}` (and `only dark` under `wa-dark`) opts out of Chromium's forced dark mode, and `<meta name="darkreader-lock">` out of Dark Reader. Without them the light scheme was darkened a second time: dark grey, black cards, icons gone.

Meaning is fixed: green = on or fine, amber = needs you, red = error or can't be undone, the brand blue = the primary action or the current page.

## 4. Components

Cards and layout: `.card` (with `.card-head`), `.cards` of `.stat` cards, `.row` (a name on the left, `.actions` on the right), `.actions` (buttons that wrap), `.cinput` (`.wide` for full width), `.page h2`.

One gap (TEN-767): `--gap` (16px) in `styles.css` is the space between two cards, and between a card and whatever stands above or below it: a heading, a row of tiles, a banner, a line of text, a search box, another column on a phone. Cards side by side are the same distance apart. The column sets it (`.page`, `.col`, `.ov-side`, `.lg-main`, `.chat-q`, and the grids `.cards`, `.cols`, `.int-add`), and what stands in a column has no top or bottom margin, so two cards can't touch and margins can't add up: never give a card a margin or a `.mt`/`.mb` to move it from its neighbour; those are for the inside of a card. A region that is drawn again in place is a `<div>` with an id and no class, directly in a column: that makes it `display:contents`, so its cards stand in the column itself and an empty region takes no room. (So measure or wait for something inside a region, not the region, which has no box.) Chat's messages are the same distance apart; the tool cards inside one run are 8px apart, because the run is one item. `TestCardGapsInChrome` measures every page at 1280px and 390px, with data and with every control failing; `-v` prints each gap.

Pills: `.on-tag` (green, "active"), `.risk` (amber, "can change things"), `.tag` (cyan), `.tag-new` (amber, "New").

Buttons: `.btn`, `.btn.sm`, `.btn.on` (primary), `.btn.danger`.

Banners: `.banner.ok`, `.banner.err`, `.banner.info`, `.banner.warn` (the ui-flash and status-strip partials make them).

Overview (`overview.go`, `dashboard.html`): "Needs you" (`.ov-needs`: a line each for what waits, with its link, or "Nothing needs you right now"), a range switch (`.ov-pick`, below), the tiles (`.cards`: the agent's state, then tokens, estimated cost and tasks for the range, each with the last seven days as small bars, `.ov-spark`), one chart, and under it what happened (`.ov-feed`, each line a link into Logs) beside the small cards (`.ov-side`). The figures come from the run records; the cost is those tokens at the operator's rates and is left out, everywhere on the page, while none is set. The chart (`.ov-chart`) is bars sized on the server, a bar an hour (1 day) or a day, input under output with a 2px gap, against a scale whose quarters are round numbers; no script and no chart library. The tallest bar carries its figure, every bar has its figures in its `title`, and "Show the numbers" under the chart is the same data as a table. Its two series colours, `--ov-in` (the brand blue) and `--ov-out` (`#00a888`), pass the colour-blind and contrast checks on both the light and the dark card. What happened is written in the page's words from a record's fields, never as the record's own message, and never with what was said in a turn, which the log book keeps masked.

The Overview's range switch (TEN-766) is a segmented control: a GET form (`.ov-pick`) of three radios in `.ov-range`, so the arrow keys, the focus and "chosen" are the browser's. The highlight is one element, `.ov-thumb`, which CSS slides to the checked option (`:has(:checked)`, 180 ms; no slide with `prefers-reduced-motion`). A choice submits the form through Datastar: the address follows with `history.replaceState`, so there is no history entry a click, and `GET /` answers a Datastar request with the four regions that read the range and nothing else (`range-all`: `#range-tiles`, `#range-chart`, `#range-feed`, `#range-split`). They are always on the page and are `display:contents` (`.ov-part`), so they add no box to the grid. "Show the numbers" stays open across a switch. Without scripts a Show button submits the form. Three things hold it together:

- The form has no `action`. With one, the tap guard would drop a second choice made before the first is answered. Datastar aborts the form's earlier request when it asks again, so the last choice wins.
- `GET /` sends `Vary: Datastar-Request`. The page and the answer to a switch share an address; without it, Back from another page showed the stored answer in place of the page.
- A request that fails shows the "didn't go through" toast and puts the switch and the address back to the range the figures are for (`data-range` on `#range-tiles`).

Tool calls in a row: the chat draws a turn's tool cards inside a `.toolrun`, a `<details class="toolrun-fold">` (its `<summary>` says "Ran 4 tools", or "4 tools" and the newest one still running, and counts the failed; a script counts as one and so does each call it makes, so the number is the number of cards) followed by `.toolrun-body`, which holds the cards and the "thought for" lines between them. The fold is closed, so a run takes one line; one call alone is drawn as its card (`.toolrun-fold.one` is hidden). A run ends at the agent's next words, a component or a notice. The live stream (`toolRun` in `ssr_chat.go`) and the saved transcript (`toolRunOf`) draw the same elements. A run's id starts with a letter: the stream appends to `#<id>-body`.

Tool groups on Tools are `<details class="tgroup">`, closed, with the group's line as the `<summary>` (`tgroup-head`: name, "3 of 8 on", Turn on all / Turn off all).

`.modal` with a `.modal-card` (`.wide` for a form) is the popup, a box over the dimmed page. Four pages use it. Update shows one when this Tenant restarts on a new version, which ends the sign-in. Sub-agents edits a sub-agent in one (`agent-edit`): Edit asks for it through Datastar at the link's own address (`@get(el.href)`, so the row's name is in no expression) and the answer fills `#agent-edit`, which is always on the page; its one form's OK posts to `/agents/edit`, which saves only the boxes that were changed and answers with `#agents-body` without the popup; Cancel and Escape empty `#agent-edit` and save nothing; an error is a toast (`.toast-wrap` sits above the popup) and the popup keeps what was typed. Scheduled jobs has one for the defaults and one for a job (`jobs-edit`): Edit fills `#jobs-edit` the same way. A job's starts with the job itself (`job-form`: what it does, When, Time zone, Name, and Save, TEN-761), then its permissions, where there is no OK, because every control saves at once and the answer draws the popup again; Done and Escape close it. Chat's Conversations (TEN-742) lists the last 30 in one: the button gets `/chat?sessions=1`, which fills `#chat-sessions`, always on the page; Close, Escape and an opened conversation empty it, and Rename keeps it open. A popup is for one small form or one message, never for a page's main content.

Components the agent answers with (TEN-517): a `ui_render` tool call is drawn as `.comp-wrap` in the chat instead of a tool card, by `internal/uicomp` from the call's arguments. `.comp.comp-table` is a `.table-wrap` holding a `<table>` with an optional `<caption>` and a `.comp-source` line; `.comp.comp-steps` is an `<ol>` of `.step.todo|doing|done` with a `.mark`. Every string is escaped text and no attribute is ever built from model data, so a component carries no link, image or script.

Two kinds answer back (TEN-518): `.comp.comp-choices` is a row of `.btn.sm` buttons, and `.comp.comp-form` a `<form>` of `.field` labels with `.cinput` inputs and a `.btn.sm.on` submit. Both post to `/chat/send` through Datastar signals (`component`, `choice`, `f_<id>_<name>`); the server fills the message from the saved call and tags it, and the user bubble shows `.via` ("via form"). The only variable attribute values are the call id (`[A-Za-z0-9_-]`) and field names (`[a-z][a-z0-9_]*`), both checked before they are written; an id that fails the check draws the component static.

One value in a row is edited in the row (`.sess-rename`): a `<details>` whose summary is the button, holding one input and Save. A conversation's Rename and each of the Run limits (TEN-762) use it. Saving closes it, an error leaves it open with what was typed, and a limit has no confirm step, because it only stops or shortens a run.

Advanced options hide behind an expander. It is used for the Research options ("Research exactly what I typed") and the Sub-agents instructions editor:

```html
<details class="advanced"><summary>Advanced</summary>…</details>
```

The partials in `templates/ui.html` are parsed into every page set (`parseSSR` and `logsTmpl`):

```html
{{template "ui-flash" .}}                      <!-- .Msg → banner ok role=status; .Err → banner err role=alert -->
{{template "ui-off" "Sub-agents aren't available on this Tenant."}}   <!-- a nil control -->
{{template "ui-empty" "Nothing is waiting for you. When your agent needs your OK, it appears here right away."}}
{{template "ui-busy" .Busy}}                   <!-- a BusyView: dot, title · since, detail, Stop/Cancel -->
{{template "ui-confirm" (confirm "/models/remove" "Remove" (printf "Your agent can no longer use %s." .Name) "name" .Name)}}
{{template "ui-confirm" (confirmGo "/models/use" "Use this model" (printf "Every answer from now on comes from %s." .Name) "name" .Name)}}  <!-- a "go": not red -->
```

`ui-status` is the strip itself: `/ui/status` renders it, and so do every in-place answer (`formReply`) and Chat's send. Loading is a class, not a partial: `<span class="loading">Counting</span>`.

Text an agent or a request wrote goes through `visibleText` before it is shown (`{{visibleText .Detail}}`): characters that draw nothing or reorder text (controls, bidi and zero-width marks, tag characters, fillers, variation selectors) show as `⟨U+202E⟩`, and 3 or more blank lines as `⟨N blank lines⟩`. `waited` turns seconds into "waiting 3 min".

The activity rail (TEN-520): `.chat-row` holds the chat and `details.activity`, a native toggle whose `#activity-rail` (inside `.rail`) receives one `.line` per event the terminal app's feed would show (`k-turn`, `k-tool`, `k-ok`, `k-err`, `k-sys`), appended by the events stream and capped at 200 by removing the oldest. No script: the toggle is the browser's; the state is not remembered across a reload. The rail scrolls on its own, like the terminal app's feed: it takes the height of the chat row (`.activity::details-content` is the flex box that bounds it; on a phone it is at most 30% of the screen and shrinks to fit), so a long run never makes the page longer or runs under the message box. `.rail` is `column-reverse` around the lines, which puts the scroll's start at the bottom: it shows the newest line and follows it, and stays where you scrolled it (`TestChatRailScrollsInChrome`).

The context meter (TEN-737): `.ctx-meter` is a button in the message box's row that shows how full the model's window is, as a percent and as its own fill. It opens `.ctx-pop`, the second use of the popover for content after the alerts bell: centred, with no anchor and no script, always in the page so the stream keeps it current. In it are the total, `.ctx-bar` (a span per part, sized by `flex-grow`), `.ctx-rows` (a row per part in the bar's colours), where the conversation compacts itself, when it last did, and the buttons Compact and New conversation (what `/clear` and `/new` do; there is no second button for it). Only `#ctx-meter` and `#ctx-body` are patched. The buttons (`.ctx-actions`) lie outside both, so new figures never close an open confirm step. "About" stands before the total whenever it is Tenant's estimate and not the model server's own count (`ContextReport.Exact`). The rows are shares of the total, not measurements.

The command list (TEN-737): `.cmd-menu` shows while the message box holds one word that starts with `/`. It lies over the conversation and not in the flow, because with a full approval queue it would push the message box off a phone's screen.

## 5. When to confirm

An action gets a confirm step when it:

- (a) loses something the page can't bring back: delete, remove, clear, or disconnect a service whose sign-in you'd have to redo;
- (b) cuts everyone off a channel;
- (c) lets the agent, or another person, do more without asking;
- (d) changes every answer.

No confirm on Deny, Chat's Stop, "Ask me again", tightening a mode, or "Keep them at Ask": friction goes on "go", never on "stop". Research's Stop is the exception: it throws the run away (a), so it confirms (D20).

The step is the `ui-confirm` partial: a native `<details>` whose summary is the first button (it flips to Cancel), a consequence sentence, and a form that posts `confirm=yes`. It needs no JavaScript. Build it with `confirm` for (a) and (b), which is red (§3), or `confirmGo` for (c) and (d), which isn't. The server enforces it where the route is mounted:

```go
mux.HandleFunc("POST /models/remove", needConfirm(nil, s.handleModelRemoveForm))                      // always
mux.HandleFunc("POST /safety/mode", needConfirm(confirmUnless("mode", "ask", "deny"), s.handleMode)) // only when loosening
```

- Without `confirm=yes` (read with `r.FormValue`), the answer is 428 "Nothing changed: that needs a second click to confirm." and the handler never runs.
- `confirmUnless(key, safe…)` is fail-closed: the step is skipped only when the trimmed, lowercased value is one of the safe values. `ALLOW`, `" allow"`, `on`, `always`, `yes`, `1` or a missing field all confirm. A handler that sets a mode still rejects anything outside exactly ask, allow and deny.
- The gate runs before the handler's own checks, so with no model control wired, `POST /models/use` without `confirm=yes` is now 428 where it used to be a 303 to the page.
- Confirm is friction, not security. The session cookie (a random session id with a 7-day life that Log out ends, never the key: cookies reach every port on the host), `checkOrigin` and `checkCSRF` are the boundary. `/api/*` isn't gated: a JSON client acts deliberately.

Every route that changes something is in `reviewedMutations` (security_test.go), the TEN-213 ledger, with when it confirms; `TestRouteInventory` posts each one on the real mux, every spelling of "more" included, and fails on a route nobody classified.

### Confirming a fleet machine from another computer (TEN-545)

Confirming a pending fleet machine is the one action that is not open to "any signed-in browser". The six digits tie the record to the machine the person is looking at. By default they are also taken only at the computer running Tenant (`atThisComputer`: loopback peer, loopback name, no proxy header, a live session, never the API key), which ties the person to the master: a session cookie that leaked, a browser left signed in somewhere, or someone on the tailnet who should only look cannot confirm a machine of their own.

A master with no screen (Server Core, a headless box) needs a console for every machine under that rule. Decision, 2026-11-24: the operator can turn on confirming from a signed-in browser elsewhere. What stands in for "at this computer":

- **Off by default, and turned on only by a person at the master.** `fleet.remote_confirm` in `config.json`. `tenant fleet remote-confirm on` asks at a terminal before it turns it on and refuses a standard input that is not one, as `tenant fleet confirm` does; `/fleet remote-confirm on` is taken from a typed line only; turning it off needs nobody. There is no switch on the dashboard: a session elsewhere must not open the door it then walks through. The running Tenant reads the file again at each confirmation, in the handler and in the control behind it; a file that can't be read is off.
- **The sign-in key again, every time.** The form from a browser elsewhere has a key field (`keyAgain`). It is compared as sign-in compares it, taken from the body only, and wrong keys are slowed per address by sign-in's own count. A session alone is not enough.
- **The page's own form only.** A live session and the dashboard's Origin (`signedInBrowser`). A request that carries only the API key is refused, on or off.
- **The per-machine wait is unchanged**, and attempts are still taken one at a time.
- **The records say where.** Every refusal and the confirmation itself carry the surface `dashboard-remote` with the session's tag and address (`security/4323`, `security/4324`, `fleet/1002`, `fleet/2102`). Behind `tailscale serve` or a proxy that address is always loopback, so the record also holds what the proxy said of who it passed on (the tailnet login, else the forwarded address), in quotes and marked as not checked (`proxySaid`). Turning the setting on or off is a Security record too.

Weighed and not built: a list of addresses that may confirm. The LAN listener already refuses every source outside the private ranges and the operator's list before sign-in (`lan.go`); behind `tailscale serve` or a proxy every request arrives from loopback, so such a list would decide by a header the proxy wrote. The key is the check that holds on every route.

What this does and does not hold against, said plainly:

- **A session without the key** (a cookie that leaked, a browser left signed in) is stopped by the key field. Two limits. A browser that saved the sign-in key may offer to fill the field in: the field is marked `autocomplete="new-password"`, which browsers mostly honour, and a browser left open is then only as safe as its password store. And a session can already drive the agent and answer its cards; on a master where the agent may run commands, a determined session holder can have it read `dashboard-auth-token`. The key field raises the cost and leaves records; it is not a wall.
- **Whoever holds the key** is not stopped by anything here, and could not be: the API key and the sign-in key are one secret. Refusing the bare `Authorization: Bearer` request keeps a script from confirming by accident. A script that signs in with the key and sends the form with the dashboard's Origin is a signed-in browser as far as the dashboard can tell. Before this setting the key's holder could confirm only on the master itself (or by way of the agent there); with it on, from anywhere the dashboard is reached. So the setting is only as safe as the key is kept: do not turn it on while a script or a log shipper on another machine holds the key. A token scoped to reading logs, separate from the sign-in key, would take that key away from them; it does not exist yet.
- **The file.** `fleet.remote_confirm` is as well guarded as `config.json`: the agent's file tools cannot write it, but anything that runs as the account Tenant runs as can.

What nothing stands in for: with this on, the digits no longer show that the person typing them is at the master. They still have to come from the machine's own screen, and the form says so. Leave it off on a master you can sit at.


A tap on a component's button or a form's Send counts as the operator speaking: it starts a turn like a typed message, and never asks first. It is still a message the model proposed, so the bubble says "via choices" or "via form", and a component can never send a slash command. It is not sent while a task runs.

A typed line that starts with `/` is a command, never a message (`chatCommandLine`, `chatCommand`), also behind one `!big` or `!local`, which the agent would cut off later. Only a signed-in browser runs one: the API key alone gets a row that says so. An unknown word is refused and stays in the box. `POST /chat/interject` and the socket take no command at all. A typed command has no confirm step, `/clear` included: typing the word is the deliberate act. Compact has none either, because the archive keeps every message; its route takes only a signed-in browser with the dashboard's Origin (`signedInBrowser`).

## 6. States

Every page shows each of these that can happen to it, and a page test covers each (a states table in the page's own test file).

| State | How |
|---|---|
| off | the control is nil: `ui-off`, "<Feature> isn't available on this Tenant." |
| empty | `ui-empty`: one sentence that says it is empty ("No scheduled jobs yet.") |
| loading | `.loading`, only where a result arrives after the page: the Quality check run, Research, connecting or testing a remote service, and Model's server check (shown while its post is out: `data-indicator:_checking` on the form, `data-show` on the text). Every other page renders complete. |
| error | `ui-flash` with `?err=` (`role=alert`), shown only with the mark `redirectFlash` adds (below); on a page whose forms don't reload (§8), an error toast |
| success | `ui-flash` with `?msg=` (`role=status`), marked the same way; on a page whose forms don't reload (§8), a toast |
| busy | the alerts bell on every page (it turns amber, and the line is behind it; for Chat it adds "New messages are added to this task."), and `ui-busy` where a page has its own work (Research) |

**A flash is the dashboard's own words.** `redirectFlash` is the one writer of `?msg=` and `?err=`, and adds `&flash=`, an HMAC of the message under a key made when the process starts. A page reads them with `issuedFlash`, which returns nothing when the mark does not verify, so a crafted link can't put its sender's words in a banner. A bookmarked flash shows nothing after a restart.

**Errors (D21).** A handler shows a control's error only when it is a `PlainError`, which an adapter returns for the failures it can phrase ("A sub-agent named X already exists."). Anything else shows the action's fixed plain message, and the raw error goes to the log:

```go
redirectFlash(w, r, "/agents", "", s.flashFor(r.Context(), "helper add", err, "Couldn't add that sub-agent."))
```

Secret routes never put a control's error in a URL.

**Logging (D29).** New dashboard code never calls `s.log.Warn` or `s.log.Error` and adds no events: it reuses `ActionFailed` (2201, through `flashFor`) and `RenderFailed` (3001).

**The alerts bell (TEN-547; it was a strip across the top of every page).** `layout.html` puts a bell at the right of the header: `<button class="bell" popovertarget="alerts">`, drawn by CSS, with the popover `#alerts` under it. In the popover is `<div class="status-wrap" data-init="@get('/ui/status')" data-on-interval__duration.20s="@get('/ui/status')">`, which is never patched, around `#ui-status`. `statusView` fills it from the controls on each request: this dashboard's chat (Stop), the approval count, and the new-safety-check notices. `ui-status` also sends `#alert-n`, the red count on the bell: the approvals waiting plus the notices (`StatusView.AlertCount`), nothing for none, `99+` past 99. A busy agent is not an alert: it turns the bell amber. The queued ("#N in line", Cancel) and "busy with" lines read serve's turn gate, but today only the dashboard's own chat enters it: scheduled jobs, Discord, iMessage and alert investigations run their own agents alongside and never block Chat, and the terminal app has no gate. Those two lines are future work (ticket: one turn gate for every surface); until then only "Your agent is answering a message" can show. While busy `#ui-status` polls itself every 3s; idle, the answer is exactly `<div id="ui-status" class="status-strip"></div><span id="alert-n" class="bell-n"></span>`, and the popover says "Nothing needs you right now." The poll is left out of request logging.

Where the popover opens: 8px under the bell, its right edge on the bell's, and never nearer than 16px to the left edge of the screen (`top:calc(anchor(bottom) + 8px); right:min(anchor(right),max(16px,calc(100% - 476px)))`, 476px being the box's 460px and that margin). On a phone the bell sits left of the theme button and the box is as wide as the screen allows, so the margin wins and the box has 16px on each side. It is `anchor()` and not `position-area` on purpose: an area reaches only from the screen's edge to the bell, and a box wider than its area hung 40px off the left of a phone's screen in Chromium 143 and sat flush against the edge in 158 (found on Windows Server 2025's Edge, 2026-12-07). `TestStatusStripPhoneInChrome` holds the margins and the place under the bell; `TENANT_CHROME=<path>` runs the browser tests in a Chromium of your choosing. A browser without anchor positioning gets the box fixed at the top right (`top:64px`, `112px` on a narrow screen).

## 7. Mobile

- Every page works at 390px wide: no sideways scroll of the page, the sidebar or the menu, and every visible control ends inside the screen (`TestUIShellInChrome`, with long names, long URLs and many rows).
- Under 640px the nav is a drawer (the Popover API: Menu opens it, Esc or a tap outside closes it, Log out is at its bottom). The grid is `100dvh`, and the gutter is 16px.
- Long names and URLs break anywhere (`.page{overflow-wrap:anywhere}`). Only these inner scrollers may be wider than their box, and they scroll inside it: `.table-wrap`, `.lg-grid`, `pre`, `.diff`, `.q-detail`, `.bubble.md table`, `.tool-io`.
- Wide tables go in `<div class="table-wrap">`; the approval queue and the mode rows are cards.
- The page uses the window's whole width. Wider than 1000px a page with a list is two columns, `<div class="cols">` of two `<div class="col">`: the forms and settings on the left, the list on the right, each scrolling on its own, so the page stays one screen tall (Research, Sub-agents, Tools, Scheduled jobs, Fleet, Approvals & safety). `.cols.swap` shows the first column on the right: the list comes first in the markup so a phone shows it first. `.cols.even` is two halves (Access: iMessage, Discord). A region that holds `.cols` needs nothing for that: it is no box (§4, one gap), so the columns fill the page themselves. Memory's fact list scrolls inside the page the same way. Under 1000px the columns stack and the page scrolls.
- One button size: `.btn.sm` is drawn as `.btn` (the name stays in the templates). A button never wraps or shrinks; the text beside it does.
- On Access, a row of "what conversations may do" has its buttons in a column on the left and the words on the right (CSS `order`, wider than 640px), so the buttons line up whatever the words say.
- Integrations lists what you add first (a closed card for each service not connected yet, and GitHub's "watch a repository"), then what is connected as a list, each row's settings behind Settings.
- On touch screens buttons, nav links, the menu button and confirm summaries are at least 44px tall.
- An open `.confirm-box` floats over the page (`position:fixed`), so opening or cancelling a step moves nothing and the page never jumps (TEN-547). Wider than 640px it hangs under its own button by CSS anchor positioning (`anchor-scope` keeps it on its own step) and flips up or left when there's no room; without anchor support, and under 640px, it is a sheet at the bottom centre, 16px from the bottom. On a phone the page gets half a screen of room at its end while a step is open, so the last step's Cancel can be scrolled above its sheet.

## 8. Datastar

- Scheduled jobs' add form: **What it does** comes first, and right under it the place to write the job (TEN-761): a box for instructions, four lines tall that grows with the text (`field-sizing`, with `rows` and the drag corner where a browser lacks it), or a line for a command, each with an example as its placeholder. Both are always in the form (`prompt`, `command`) and CSS shows the one that goes with the kind, so it works without script; `cronPromptOf` reads that one alone, so instructions left in the hidden box are never run as a command. When, Time zone, Name, the Custom card and the typed schedule are one partial, `job-when`, which a job's popup uses too, filled in with what the job has.
- **A job's Save** (`POST /cron/edit`, a signed-in browser only) sends the control only what was changed. When the job runs a command or makes changes, Save is a confirm step, and the server asks for it when the text changed (`cronAsksFirst`), not for a new name or schedule. A greyed, hidden first button keeps Enter in a box from passing the step. The form carries the name of the job it was drawn from (`seen`, `CronJobView.Seen`): a job that changed since is not overwritten, and the popup keeps what was typed. The form's id is made from the text alone (`TextKey`), so a permission changed under it keeps what is typed, and a save empties the typed schedule. A job's kind and where it runs are not offered.
- **What a job gets, it gets as the popup showed it.** Your agent may change a job while its popup is open. `Seen` is a hash of everything about the job but whether it is on (its text, schedule, zone, name, kind, place and permissions, the defaults it follows included). Every form in the popup sends it as `seen`, and the control compares it inside the engine's lock. A change that can give more (Allow, Outside the sandbox, a machine added, Default, Use the defaults) is refused when it is missing or no longer the job's, and the popup is drawn again (`cronMoved`). A change that takes away (Deny, In the sandbox, Take out) is never held up by it.
- **A job with a power is the operator's to start.** Run now and Turn on of such a job, and turning on "Scheduled jobs may make changes", take a signed-in browser; the API key gets the 403 and the Security record the settings get. The key may still turn such a job off, delete it, and turn the switch off. `POST /api/cron/{id}/run` never starts one. The control checks again when a run that waited in line begins. On the routes that take only a signed-in browser that check comes before the confirm step (`cronInPerson` around `needConfirm`), so a script never gets a 428 from them.
- When is a list of common schedules and Custom. Custom opens a card with no script (`.cronadd:has(select[name=preset] option[value=custom]:checked)`): Daily, Weekly, Monthly or Yearly, the minutes past the hour, a date for Monthly and Yearly, and a week of hour boxes, `name="slot" value="<column>-<hour>"`, Monday first. The grid's `data-on:` expressions make a drag tick or clear the block between where it began and the pointer; without Datastar each box still ticks. `customSpec` turns the boxes into one crontab line, so in a weekly job every ticked day runs at the same hours, and it says so in plain words when they don't (`TestCustomSpec`). The time zone is a list. A typed schedule is behind "Type a schedule instead". The Custom card and the typed schedule have no hint line. **Where** lists This computer and the fleet's machines (no groups), and is there only when the fleet has one; a job on a machine is always a command. **Permissions** (`#jobs-own`) is a closed expander with a list per setting, `Default: Allow` or `Default: Deny` first, and the fleet machines; what stays at Default follows the defaults. CSS hides it for a job that runs a command, here or on a machine, and what was picked in it before is not used (`cronOwn`). Without a signed-in browser (the API key alone) these fields and **Where** are refused.
- A scheduled job's card says state in pills: `may leave the sandbox`, `may use the computer` and `starts outside the sandbox` (`.risk`) when it was given that, `own settings` (`.tag`) when it has any value of its own, and, in red (`.act-errtag`) with **Run now** greyed, `fails while changes are off` when the switch above stops it or `fails while Run commands is Deny`. A job on a fleet machine has neither red pill; it has the state it is in there, amber (`.risk`): `unknown` (the machine is out of reach, paused, revoked or gone: never shown as failed), `not placed` (it did not take the job), `waiting` (it has not answered yet), `held` (the switch, Run commands or the machine's own permissions stop it), or green (`.on-tag`) `running`. No state pill means it is there and waits for its time. One line under it says why, in our words: a raw error stays in the log. Its `next` is the one the machine reported, and it is left out when the machine left, is revoked or is paused. Every card says `runs on` and has **Runs**, a link to its records in Logs; what a command printed on a machine is never on the page.

- Datastar (`/datastar.js`) is the only page logic. The one other script is `/theme.js` (TEN-547), loaded blocking in `<head>` so the first paint has the right scheme; it sets `wa-dark`, runs the theme toggle, and keeps the chat log and the activity rail at the newest line (scrolling up stops that until you scroll back down or send a message; `TestChatFollowsInChrome`). No other hand-written JS, no inline `<script>`, no `on*=` attributes (`TestTemplates_NoInlineJS`). The browser enforces it: every answer carries `Content-Security-Policy: frame-ancestors 'none'; script-src 'self' 'unsafe-eval'; object-src 'none'; base-uri 'none'` (D31; Datastar evaluates its attributes, hence `unsafe-eval`) and `X-Content-Type-Options: nosniff`. An inline script, an `on*=` handler or a `javascript:` link doesn't run (`TestCSPInChrome`).
- Use the colon syntax: `data-on:click`, `data-bind:text` (`TestTemplates_NoDeadHyphenDatastarAttrs`).
- A `data-init` or `data-on-interval` that opens a GET goes only on a wrapper that is never patched; otherwise every patch opens another request. The one exception is the busy strip's own 3s poll, a one-shot GET.
- Stream openers use `{retryMaxCount:1000000, retryMaxWait:5000}` (Research adds `openWhenHidden:true`).
- A stream whose loss the operator must see (the approval queue, Research) shows the paused banner. The opener's own fetch events drive it, not `data-indicator`, which stays on through every retry of a dropped stream:

  ```html
  <div data-signals:_live="true" data-on:datastar-fetch="evt.detail.el === el && ($_live = !['error', 'retrying', 'retries-failed', 'finished'].includes(evt.detail.type))" data-init="@get('/events?only=approvals', {…})">…</div>
  <p class="banner warn live-off" style="display:none" data-show="$_live === false">Live updates paused. Reload the page to see new requests.</p>
  ```

  A dropped connection, a refusal or the stream ending shows it at once, and the stream's next patch hides it. So such a stream sends a patch as soon as it opens (a snapshot); otherwise a reconnect leaves the banner up. `TestLiveBannerInChrome` checks it.
- A Datastar request answered 401 means the sign-in has gone stale (the key changed, or another Tenant on this host signed the browser in): the status wrapper in `layout.html` sends the page to the sign-in form, which brings it back. One refused request, not one every 20s in the Security log.
- Buttons that send a decision carry `data-indicator:_sending` and `data-attr:disabled="$_sending"`, so a double tap sends once.
- Patches are outer `datastar-patch-elements` (the toast's is `replace`), keyed on element IDs. The IDs are a contract: `#ui-status`, `#toast`, `#approval-queue` (items `#q-<id>`), `#approval-note`, `#research-live`, `#research-history`, Chat's `#chat-cur` (the answer being written), `#tool-<tag>-<turn>-<id>` (a tool call's card), `#chat-wait` (messages the task has not read yet), `#ctx-meter` and `#ctx-body` (the context figures), `#chat-cmds` (the command list, which is never patched), and `#chat-sessions` (the Conversations popup, empty while closed), the Logs page's `#lg-tree`, `#lg-props`, `#lg-clear`, `#lg-grid` (rows `#lg-rows`, paging `#lg-more`), `#lg-count`, `#lg-detail`, the Overview's `#range-tiles`, `#range-chart`, `#range-feed` and `#range-split`, and the form regions listed under "Forms that don't reload". There are no new event kinds.
- **F1:** no text from a request or an agent goes into a Datastar attribute other than `data-on:*`, and there only numbers or URLs built with `url.Values.Encode` or `url.PathEscape`. The browser decodes the attribute before Datastar evaluates it, so a quote in it would be script. Untrusted text goes in element content, where html/template escapes it. `template.HTML` is used only through `reportHTML`, which escapes first.

### Chat

The Chat page (TEN-515) opens with the conversation so far: the last 20 exchanges of the agent's working set (`SetTranscript`), each message you sent, the answers, the tool calls as settled cards, and a dim row where compaction left a summary. Then `/events` streams:

- A stream opens with the conversation as a page load would draw it (`openChat`), patched into `#chat-log` (`mode inner`). So a page that was away (a hidden tab, a lost connection) shows what finished meanwhile, once; "thought for" lines, turn times and the calls a script or Claude Code made inside a call are not in the transcript, so they go, as on a reload. Error rows go too: they are events, not messages, and putting them in the transcript would put them in the model's context. The judge's "not confirmed" note stays: it is kept beside its answer (`working.Message.JudgeNote`), where the prompt, the archive and compaction do not read it. The input box is outside the log and is not touched. A call with no result yet is left out of the transcript and drawn by the stream as a running card, which its result then settles; if the turn ends with one still open (its result came in the moment before the stream did), the log is sent once more. A page that fell so far behind that events may have been dropped (`lost`) gets the log at the turn's end, or as soon as its queue is empty, since the turn's end may be what was dropped. A question the agent has accepted and not yet put in the transcript (`wsCoordinator.asked`) is added at the end of the log.
- The end of a turn names the page's position in the stream's event id (`chatMark`: the conversation, how many messages it holds, the last one's time). Datastar sends it back as `Last-Event-ID` when it reconnects; if it is still the position, the log is not sent, so an idle page keeps its open cards; only a leftover `#chat-cur` and `#chat-thinking` are removed. The id is written only when the page has been sent everything the position covers: this stream saw the turn start, no other turn of the main agent is open, nothing was dropped, nothing is queued, and every question came from this dashboard (`unseen`: the stream does not draw a question asked in the terminal app or a channel, so a reconnect sends the log, which holds it). A turn's start sends an empty `id:`, on which Datastar forgets the last one, so a reconnect during a turn gets the log. A first connection sends no id and gets the log.
- Events queued before the log was read are already in it (`backlog`): their answer is not drawn again, and a call or result only if the log lacks it. An answer the log holds whose event is still to come (a judge is reading it) is not drawn twice either.
- A clear reaches every open page. The agent's conversation has an id that changes with each clear (`ConversationID`, empty before the first), the page's log always holds a hidden `#conv-<id>`, and each stream compares the id at most every 100 ms and when it opens. A change sends the "New conversation" row, which carries the new id, to `#chat-log:not(:has(#conv-<id>))`: a page that already shows that conversation does not match, so nothing is emptied twice, and a hidden tab (its stream is closed) is emptied when it comes back. `/clear` in the terminal app changes the same id. After a change, events are dropped until the next turn starts (a failure that was not already queued is shown), and every append names its conversation, `#chat-log:has(#conv-<id>)`, so an old turn's late event finds nothing to land on.
- Opening an earlier conversation (TEN-742) travels as a clear does: the agent's conversation id changes. A stream that sees a new id while the working set has messages draws those messages, not the "New conversation" row, into the same `#chat-log:not(:has(#conv-<id>))` (`shownChat`), and the page that asked gets the same patch in its answer. The id is read before the messages, because the agent stores the messages first. Late events are dropped as after a clear. If a task had already started in the opened conversation when the messages were read, its answer may be in them, so the log is drawn again once the queue is empty (`shown`).
- The answer being written is one bubble, `#chat-cur`, appended on the first token and morphed by id at most every 100 ms (`streamEvery`) with the plain text so far; a fast model can't flood the page or fill the broker's buffer behind a slow browser. The final answer replaces it (`mode replace`) rendered from Markdown through `internal/md`: headings, lists, code, tables and task boxes. HTML inside the answer is text (the copy has no raw-HTML parser) and script links are dropped; the text goes through `visibleText` first. A streaming answer renders as plain text until it is complete, so a half-written list or fence never flickers. Text written before a tool call settles as its own bubble, so the card sits where the call happened; a turn that ends without an answer (Stop) settles its bubble the same way, so the next answer gets its own; a bubble with only whitespace in it is removed.
- A tool call is a native `<details class="tool">` card, `#tool-<tag>-<turn>-<id>` (the connection's tag, its turn count, and the model's call id or one the stream makes up and matches by name, so a reused id or a reconnect over a page that still holds the old cards never doubles an id; a transcript rendered on load uses `#tool-<id>`): the summary is the name, a short argument and a pill (`running…`, `ok 1.2s`, `error`); the body is what was asked and what came back, capped, through `visibleText`, with "open in Logs" filtered by the message's trace. A card carries `running` until its result arrives; the result morphs the card by id, and a result whose call this connection never saw (the broker dropped it, the page opened mid-turn, or a script's call was refused before it ran) joins the run as a settled card, and is counted. A failed call is open. No script: the expander is the browser's.
- `.bubble.md table` scrolls inside its box like `.table-wrap`.

Messages during a task (TEN-736):

- Each task gets its own inbox on the turn request (`agent.Inbox`, at most 8 waiting), and a turn with an inbox reads nothing else. So nothing the dashboard sends reaches a terminal turn or a later turn of another kind, and a dashboard task never takes a message typed in the terminal app. `wsCoordinator.send` decides in one locked step whether a message starts a task or is added to the running one.
- What waits is drawn in `#chat-wait`, over the message box, each marked "waiting". The stream's tick compares the texts and builds markup only when they change, or when an answer to `/chat/send` drew the list (`waitDrawn`: a message read between two ticks would otherwise stay on the page that sent it). A waiting text is drawn cut at 2,000 bytes; the task gets all of it.
- A reply being written is cut short and asked again with the message. A tool call, or a request waiting for an OK, finishes first. The conversation shows the message where the agent read it, marked "added mid-task", live and after a reload; a half-written answer settles as its own bubble before it.
- A task that ends with messages unread starts the next one from them, with the stamp of the task they were sent into. For the operator's task that happens only while a sign-in is live (`anySession`; sign-ins end when the dashboard stops serving). Each open page draws the new task's question once (`carrySync`, `carry`, `drew`), also while that task waits behind other work.
- After Stop, or with nobody signed in, what waited is not sent: a row says why, and the message follows it whole, marked "not sent", as the only copy left.
- Not added, with a row, and the text stays in the box: a ninth message; one sent while the task is still stopping; one from a sender who is not signed in to the operator's task (also a Security record, 4303). `POST /chat/interject` answers these with 409 and the reason, and the socket with a `notice`.
- The same text from the same kind of sender within 2 seconds of a task's start is a double submit: it empties the box and adds nothing. So is the newest waiting text sent again.
- The composer empties the `component` signal before it posts, or what is typed after a tap would be sent as the tapped answer. Its post and a component's carry `retryMaxCount:0`: a retry after a dropped connection would send the message twice.

Commands and the meter (TEN-737):

- The eight commands live once, in `internal/cmdreg`, for the terminal app and this page; `chatHost` gives them what this page can do. An answer is a row (`cmdRow`), not a message: the model never sees it, and it goes on a reload.
- `/compress` and `/expand` can take longer than an answer may be written for, so they run in the background, one at a time (`chatJob`), for at most 15 minutes. Chat's Stop ends the one that runs, together with the task. The result is a broker event of kind `command`, drawn on every open page, and let through after a clear unless it was already queued then. It is never a `notice`: on `/ws` that word means a refusal of what the client sent.
- Clear, new and compact are refused while a task runs, and the typed line stays in the box. The page signal `$_busy` greys the popup's buttons. Its name starts with an underscore, so the browser never posts it. The tick sends it when a task or a slow command starts or ends, and always the first time. The terminal app's own dashboard does not know of a task typed in the terminal; the agent's lock refuses the press there.
- The tick sends `#ctx-meter` and `#ctx-body` when the agent's `ContextReport` changes. The stream that carries approvals only has no tick, so it gets neither these nor `$_busy`.
- F1 in the command list: every expression is a constant. A name is only in its button's `value`, and the expressions read `el.value`.
- `/image <path>` reads a file on the computer running Tenant through the file tools' secret guard and a size limit. At most 8 images wait, for every signed-in page together, and they go with the next task the operator starts, never with a message added to a running one: the row for `/image` and the one after such a message say so. Clearing the conversation or opening another drops the images that wait.

Conversations (TEN-742, `chatsessions.go`):

- The popup, and the routes that open and rename, take a signed-in browser only, as Fleet's changes do (`chatChange`, `signedInBrowser`): the API key gets a 403 with a plain sentence and a Security record (4303). An id is used only when the list holds it now. The button is drawn only where the list is wired, which is `tenant serve`.
- F1: an id and a title come from files, so each is only an input's `value` or text. Every expression in the popup is a constant.
- While a conversation opens, `wsCoordinator` is held (`hold`, `release`): no page or socket starts a task, clears, or opens another. The line behind the bell says "Your agent is opening a conversation", and its Stop cancels the open. Otherwise a message would run in a conversation its sender does not see yet.
- A row is greyed by `$_busy || $_opening`. `$_busy` is the stream's, compared every 100 ms, and is true during an open too, so rows grey on every page. `$_opening` is this page's own request (`data-indicator`), which also shows "Opening". The server disables the rows as well when it draws them during a task.
- A popup open on another page is left alone: it keeps its `open` mark and names until it is opened again. Opening has no confirm step, because the conversation that is left stays in the list. Rename works during a task.

### Forms that don't reload

A form post answered with `redirectFlash` reloads the page, which jumps back to the top. Every page's forms post in place instead: the page stays where it was, the row shows its new state, and a toast says what happened. A form keeps a full navigation only where going to another page is the point, or where the answer can't be shown in place:

- Logs: "Delete this view" (the page it's on is the view it deletes, so it goes to the Summary), and a plain post of "Save as view", which opens the new view.
- Memory: "Keep which fact?" (the picker's state is in the URL, which the answer has to clear), and Edit a fact and "Make this current again" (each makes a new version, and its page is the next step).
- Research, on a run's own page: Run again and Delete (both end on `/research`).
- Fleet, on a machine's own page: both Revoke steps and "Delete its record" (the page it's on can be the machine it deletes, so the answer is the list); on a group's page, "Delete this group", for the same reason.
- Remote services: Connect and Reconnect (the connection is made after the reply, the instruction to approve the sign-in on the computer running Tenant has to stay on screen, and the reload clears an address that can hold a key).
- Not converted yet: a tool's own on/off (`toolrow.html`, a button whose URL names the tool; it answers in place and has no throttle, and needs a fixed route with the name and on/off as fields) and the status strip's Stop (`ui-busy`).
- Sign in and Log out.

The rules:

- The form keeps `method="POST" action="…"`, so it still works before Datastar loads, and adds `data-on:submit__prevent__throttle.1s="@post('/access/discord/permission', {contentType:'form', retryMaxCount:0})"`. The URL is a literal (F1), and a row's values are form fields, never part of the expression. Datastar sends the form's fields form-encoded, with the `Origin` header a browser always sends on a POST, so `secure()`'s checks are unchanged. A confirm step opts in with `inline`: `{{template "ui-confirm" (inline (confirmGo "/access/discord/permission" "Allow" …))}}`.
  - `throttle.1s`: the morph reuses a row's form for the row that moves into its place, so without it a double tap on Remove removes two people.
  - `retryMaxCount:0`: otherwise Datastar sends a post again after a dropped connection, up to 10 times over about 4 minutes, and a change could land minutes after the operator gave up on it. A button that posts (a tool's on/off, the approval queue's decisions, Chat's Stop) carries it too, or the tap guard would stay up through every retry.
- **No form field is named `id`.** An input named `id` hides the form's own `id` from Datastar's morph, which then replaces the form and resets its throttle. Scheduled jobs send `job`, Research `run`, Memory `fact` and `item`, keys `service`, integrations `integration` (`TestRendered_NoFieldNamedID`). An integration's fields come from the settings catalog, so none may be named `id` there either.
- The throttle holds only while the morph keeps the same form under the finger:
  - A row a form changes has no `id` (Skills, Tools), so the morph matches rows by position and the next row reuses the form.
  - A container gets an `id` when something appears above it after a change (a fact's `#fact-actions`), so the morph doesn't match the wrong one.
  - A box inside a region a poll draws again has an `id` (the Update page's machines, `#upd-pick-<id>`, in rows `#upd-row-<id>`), so a tick stays on its own machine when the list changes under it. The morph leaves a tick the operator made alone: it compares the `checked` attribute, which neither side has. What such a box's script reads is ids, never the operator's words (a group's box carries its members' ids as its value).
  - Two buttons that take turns on one spot are one form on one route (a fact's Remove and Restore, `/memory/facts/removal`; No longer true and It's true again, `/memory/facts/valid`).
- The handler answers with `formDone` wherever it would call `redirectFlash`:

  ```go
  func (s *Server) formDone(w http.ResponseWriter, r *http.Request, page, msg, errMsg string, region func() (string, error))
  ```

  A plain POST still gets the 303 and its flash. A Datastar POST gets three patches: `#toast` (mode `replace`, so a new toast starts its fade again), `#ui-status`, and `region()`, the page's changed part rendered from a `{{define}}` with a stable ID (`access-body` renders `#access-body`), which Datastar morphs. The scroll, the focus and text typed in an input stay; an open confirm step closes, because the new HTML has no `open`. An error changed nothing, so it leaves `region()` out: an open step stays open with what was typed in it. Errors still go through `flashFor`. The region holds the page's `ui-flash`, so a banner from a plain post goes with the first in-place answer.
  - `formWarn(w, r, page, warn, region)` is for a change that happened but needs the operator's eye (the model switched, but it can't answer yet): an alert toast, and the region, because it changed.
  - `createDone` (Sub-agents' Add, Research's start, Model's server add) replaces the region whole instead of morphing it, so the form comes back empty. `createWarn` is the same with an alert toast: a server added whose tool calls weren't confirmed.
- The regions, each a `{{define}}` of the same name: Access `#access-body`; Model `#models-body`; Provider keys `#keys-body`; Update `#update-body` (its cards, or the confirm step of an update of machines; its polls draw the Fleet card alone, `#upd-fleet`, and this Tenant's own update alone, `#upd-run`); Integrations `#integrations-body`; Skills `#skills-body`; Remote services `#mcp-body`; Tools `#tools-body` (a tool's own toggle and a group's "Turn on all / Turn off all" answer with `#tools-posture`, the group's head `#tg-<hash>-head` and the changed `#tool-<name>` rows, never the group's `<details>`: an open group stays open and the page does not move); Scheduled jobs `#jobs-flash`, `#jobs-add` (after an add, with a new form ID so its boxes are empty), `#jobs-body` (with the defaults' card, `#jobs-defaults`, in it) and `#jobs-edit` (the popup, always on the page and empty while closed; a change made in it, a job's Save included, answers with `#jobs-flash`, `#jobs-body`, `#jobs-own` and `#jobs-edit`); Quality `#eval-body`; Memory `#mem-soul-body`, `#mem-facts-body`, `#mem-removed-body` (a Restore answers with its row alone, `#removed-<id>`, so the list doesn't get shorter under the finger) and `#mem-fact-body`; Approvals & safety `#safety-modes`; Sub-agents `#agents-body` (and `#agent-edit` alone, when Edit opens the popup, and `#limits` alone, after a run limit is saved, so half-typed text in the add form stays); Research `#research-ask`, `#research-live` and `#research-history`; Fleet `#fleet-body` (the list, one machine's page, a group's page, or the confirm step of a change to many machines); Logs below.
- A region may be several elements, each with its ID, when a change touches parts that sit apart. Logs: saving a view redraws `#lg-tree`; a log's properties redraw `#lg-props` and `#lg-clear`, which sit inside their `<details>`, so an open section stays open; a clear also redraws `#lg-tree`, `#lg-grid`, `#lg-count` (counted now, not the page's `data-init`) and `#lg-detail`. A form carries what its answer needs to draw them (the log, the view and the grid's filter) as fields. Keep an element that opens a GET on `data-init` out of a region.
- A form that holds a key (Model's "Add a cloud model" and "Add a model from a server on your network", a key's Add or Replace, an integration's Save) empties its key boxes when the reply arrives, after an error too, so a typed key never stays on the page; what else was typed stays. The server never puts a key into an input:

  ```html
  data-on:datastar-fetch="evt.detail.el === el && evt.detail.type === 'finished' && el.querySelectorAll('input[type=password]').forEach(i => { i.value = '' })"
  ```
- **The tap guard.** A double tap's second tap can land on what the answer moved under the finger: the next row, the page under a phone's confirm sheet that just closed, the Turn on step where Turn off was. That is a different form, which its throttle doesn't cover. So `layout.html`'s `.app` carries one guard for every page: from the moment a form with an `action`, or a button, posts (`datastar-fetch` `started`) until its answer is 400ms old (`finished`), a capture-phase click filter drops every tap in `.app`. A tap that opens a confirm step starts it for 400ms too: on a phone the sheet opens under the finger, and a double tap would otherwise press its Yes.
  - Chat's Stop buttons (`.chat-stop`: the message box's, the Conversations popup's and the alerts bell's) work while a post waits for its answer, because opening a conversation may take 150 seconds and Stop ends it. They don't in the 400ms after an answer.
  - An open confirm step's Cancel still works, and the toasts, `#toast-fail` included, sit outside `.app`.
  - Datastar sends `finished` from a `finally` block, and no post retries, so an error, a refusal or a lost connection ends it at once.
  - The chat box (a form with no `action`) and the GET streams don't start it. Without JavaScript there is none.
  - The per-form throttle and `retryMaxCount:0` stay as a second line.
  - A browser test that taps soon after an answer, or right after it opens a step, waits it out first (`tapsOpen`).
- The toast is `ui-toast` in `ui.html`, patched into `#toast` inside `layout.html`'s never-patched `.toast-wrap`, which is `aria-live="polite"`: a screen reader reads a change inside a live region that was already there, not a new element's own `role=status`. Success fades after about 3 seconds (CSS only). An error is `role=alert` and stays until its close button or the next toast. It sits top right on a desktop (on Chat lower, under Conversations and New conversation), and across the top on a phone, left of Menu, clear of the rows the thumb works on.
- Datastar patches nothing for a reply that isn't 200 (a 403, a 428 from a stale page, a 500) or for a dropped connection. `.toast-wrap` watches the posts of forms and buttons and shows `#toast-fail`, a fixed "That didn't go through. Reload the page and try again.", until the next post starts or it's closed. `needConfirm` still answers 428 without `confirm=yes`, so a stale page gets that alert, never the change.
- The Activity page is gone: the Logs page replaced it. `GET /activity` redirects to Logs with its filter (`?trace=X` becomes `trace:X`, `?source=` `log:`, `?level=error` or `warn` `level>=error` or `level>=warning`). `GET /api/activity` stays, for `tenant attach`.
- Tests: per page, a handler test that a Datastar POST gets the three patches and a plain one the 303 (`TestAccess_InlineAnswersEveryForm` and its siblings), and a browser test that the scroll and the page survive and a double tap sends once (`TestAccessInlineFormsInChrome`, which also covers `#toast-fail` on a stale page). `TestTapGuardInChrome` shows the guard alone stops a double tap that crosses rows on Access or presses the Yes of the sheet it opened, that Cancel and the toast's close still work while it is up, and that a lost connection, for a form or a button, shows `#toast-fail` and ends it. Logs: `TestLogs_InlineForms` and `TestLogsInlineFormsInChrome`.

### Another computer's words (Fleet, TEN-533)

What a fleet machine reports about itself (its system, the account it runs as, its version, sandbox and limit), the address it connected from and why its link ended are another computer's text. They reach the page already escaped by the control: printable ASCII, at most 64 characters, in quotes the text cannot close (`fleetQuote` in `cmd/tenant`, the same rule as the terminal's screens). The page shows them:

- in element content only, in a `.fl-said` cell, never in an attribute or a Datastar expression (F1);
- under words that say whose they are on the machine's own page: its "Reported by the machine" card. The lists show them in quotes only.

A request for an action on a machine is titled "On the machine "<name>": your agent wants to …", gives the machine's id on its second line, and offers no session grant. The name there is the label the broker escaped (`control.PendingApproval.HostName`).

A machine is named in a form by its id alone, in a field called `machine`, and a handler uses it only once it is one of the fleet's.

### Many machines, groups and the fleet's defaults (Fleet, TEN-546)

- **A signed-in browser only.** Every route that changes the fleet's defaults, a group, many machines or the rollout takes the page's own form in a signed-in browser (`signedInBrowser`, in `fleetChange`): the API key gets a 403 with a plain sentence and a Security record (4303), so it can do no more than before. Stopping a rollout too.
- **The same controls as this computer's.** A machine's categories and the fleet's defaults use `/safety`'s Ask / Allow / Deny control (`perm-seg` in `ui.html`, a `PermSeg`), the defaults with a fourth state, From this Tenant; every rule list uses `/tools`' editor (`rule-editor`, a `RuleEditor`). The settings for scheduled jobs follow this rule and the one above (`cronChange`): `perm-seg` without Ask (`NoAsk`, since nobody is there to answer), a job's fourth state named with the value it gives, `Default: Allow` or `Default: Deny` (`UnsetLabel`), and a setting that is fixed as one greyed button. Leave the sandbox and Use the computer are fixed in the defaults and Allow or Deny on a job, with no Default (`CronSetting.JobOnly`); on a job that can't take one (a command never sees the screen, a job on a fleet machine takes neither) the row stays, greyed. Starts, on a job only, is the same control with its two buttons renamed, In the sandbox and Outside the sandbox (`AllowLabel`, `DenyLabel`); Outside is the one behind a step. Only the four rows of what the agent may schedule have Ask.
- **The confirm step for many machines is a page.** The `<details>` step can't know which boxes are checked, so `POST /fleet/bulk`, a group's Apply and the Update page's `POST /update/fleet` answer their first post with a step the server draws (`fleet-step`, in `fleet_step.html`, in place of `#fleet-body` or `#update-body`; a whole page for a plain post): what will happen, to how many machines, their names (twenty, then how many more), those already known to be left out and why, and one form that carries the machines by id with `confirm=yes`. The second post looks every id up again. Loosening (Allow, a Don't ask rule, removing any other rule), Apply, Copy again and Update take it; Ask, Deny, a Block or Ask first rule and removing a Don't ask rule go at once. A selection is at most 1024 ids, each `m` and 16 hex digits, duplicates dropped, before anything is looked up. "Every machine shown" (`all=shown`) is worked out by the server from the same group filter, never from a list the browser sent.
- **What is done is what was shown.** A group's rule and a group's members change with no step, because they move no machine; so a step drawn before such an edit must not act on it after. A step that lays the fleet's layers (Apply, Copy again, a group's Apply) carries their name (`FleetView.LayersKey`, a hash of this Tenant's own settings, the defaults, the fleet's rules and the groups) and its second post is refused, and the step drawn again, when that name has changed. A group's Apply carries the members it named and applies to those only. The confirm form of a pending machine carries the name of the settings it listed (`FleetStart.Key`) the same way: a machine in a group starts with the group's rules, and one added between the page and the digits confirms nothing. A post without the field is not held to it: the check is for the person at the page, and the session is the boundary (§5).
- **The answer says what happened to each machine**: "Done on 5 of 7." then one line for each machine that was not changed, with why. A plain post gets the page itself, not a redirect, since the lines don't fit in a flash; an in-place answer with a failure is an alert toast.
- **Words.** A group's name and a rule are the operator's own words, shown through `visibleText`; a name in a link is escaped (`FleetGroup.Href`), and a name is checked against the group-name rule on the way in. A rollout's reasons are the update's lines, which quote what the machine said: element content only.

**Where a machine may be confirmed.** `POST /fleet/confirm` is the one dashboard route that works only for a browser signed in on the computer running Tenant (`atThisComputer`), unless the operator turned remote confirmation on there (§5, TEN-545): a loopback peer address, a loopback name in `Host`, no proxy header (`Forwarded`, `Via`, `X-Forwarded-*`, `X-Real-*`, `Tailscale-*`, `Cf-*`), and the session cookie, never the API key. Anything else gets 403 and a Security record (4324); the page shows such a browser where to confirm instead of the form. Attempts are taken one at a time, and after five failures for one machine each further one doubles a wait, up to a minute, as sign-in does per address. There is no `/api` row that changes the fleet.

## 9. A new page

1. Go: an interface for its control, render-ready view structs, `SetX`, and `mountXSSR` called from `routes()`. Handlers are nil-safe: a nil control renders `ui-off`.
2. A template with `{{define "content"}}` that uses `ui-flash`, `ui-off`, `ui-empty`, and `ui-confirm` for every action §5 covers.
3. A nav line in its D15 slot in `layout.html`, a title equal to its label, and a `.Page` key.
4. Mutations are form POSTs answered in place with `formDone` (§8; `redirectFlash` only where a full navigation is the point), each dangerous one wrapped in `needConfirm`, its errors through `flashFor`.
5. Styles only inside the page's marker block at the end of `styles.css`, using the classes above first.
6. Tests: register a fake from an `init()` (`harnessFakes`, `harnessPages` in `render_all_test.go`), a states table, the confirm rows, and the page passes the plain-language and 390px sweeps unchanged.

## 10. Assets and caching

- `layout.html` links the stylesheet and Datastar by content hash, `{{stylesURL}}` and `{{datastarURL}}` (`/styles.css?v=<16 hex of SHA-256>`), computed once at startup (`newAsset` in `ssr.go`). The hashed URL is `Cache-Control: private, max-age=31536000, immutable`, so a browser fetches each once per build: the second page takes 0 bytes of them (`TestAssetsCachedInChrome`). A new build's bytes get a new hash.
- Any other URL (no `?v=`, or an old one from a page opened before a restart) is `private, no-cache` and revalidates: its `ETag` gets a 304 while the bytes are the same.
- `private`: the assets need the sign-in. The sign-in page links neither; it carries its own `<style>`.
- Each asset is gzipped once at startup and sent with `Content-Encoding: gzip` and `Vary: Accept-Encoding` to a client that takes gzip, as is otherwise. The two have different ETags.
- Nothing else is compressed. A page mixes the operator's secrets with text a request put there, so compressing it leaks the secrets by size (BREACH), and gzip would buffer the streams.
