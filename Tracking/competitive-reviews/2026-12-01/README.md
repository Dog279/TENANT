# Competitive review: Tenant vs OpenClaw vs Hermes Agent (2026-12-01)

**Overall (average of judges A, B and C): Tenant 6.4 · OpenClaw 7.5 · Hermes 7.3.**
On 2026-11-13 it was 6.2 · 7.5 · 7.2, and on 2026-10-02 it was 5.7 · 7.5 · 7.1. Tenant gained a quarter of a
point, all of it from three things: it can now be downloaded and installed by anyone, Fleet shipped, and the docs
match what can be downloaded. Tenant is still third. Under the security and reliability lens it is first for the
first time, by a margin too small to call. Eleven of its fourteen scores did not move, and six have not moved in
three reviews.

## What was compared

- **Tenant:** `main` at `a8d96a09`, which is also the tag `v0.4.0-beta.2`. The repo is now public.
  What a user gets is the full release `v0.3.0` (2026-12-01), so anything only in the betas counts for less.
- **OpenClaw:** stable v2026.11.13 (2026-12-01). Repo checked at `cca9b94b7`, which is `main`. Main is about 6,170
  commits ahead of stable (about 17,500 last run), so far less is "main only" this time.
- **Hermes Agent** (Nous Research): stable v0.23.5 (2026-11-28). Repo checked at `d29f6663`, which is `main`, 2,535
  commits ahead of stable. Where they differ the stable tag was scored.

## Method

The same as 2026-11-13, with the changes listed below.

1. Three researchers each wrote an evidence report on one product: [Tenant](dossier-tenant.md),
   [OpenClaw](dossier-openclaw.md) and [Hermes](dossier-hermes.md). Each has the same 14 sections and a table of
   what changed since 2026-11-13.
2. Four judges scored all three products 1–10 on the same 14 capabilities, following [the rubric](rubric.md), each
   without seeing the others' cards:

   | Judge | Lens | Model | Anchored |
   |---|---|---|---|
   | [A](judge-A.md) | Power user: the most capable agent today | Claude Opus 5.5 | Yes |
   | [B](judge-B.md) | Security and reliability: a home server left unattended | Claude Fable 5.2 | Yes |
   | [C](judge-C.md) | Newcomer's guide: choosing one to self-host today | OpenAI `gpt-5.6-sol`, through Codex | Yes |
   | [D](judge-D.md) | None, equal weights | DeepSeek V4.1 Flash on the DGX ring | No |

3. A referee rules on any score where the judges are more than 2 points apart. None were, so it did not run.
   Five scores were exactly 2 apart; see "Where the judges split".

**Changes to the method this run**

- **Four different models.** Each lens has its own model. A, B and C start from that lens's 2026-11-13 card (and
  from the referee's two rulings) and move a score only where the evidence changed. The earlier reviews did not
  record which model scored each lens.
- **The rubric is saved.** The earlier prompt was never kept. [rubric.md](rubric.md) rebuilds it from the
  2026-11-13 cards and referee notes.
- **Every card has three new sections:** wins over the rest, a gap table for every row where Tenant is behind, and
  the three scores the judge is least sure of.
- **Every evidence report has a table of defaults**, an "Evidence" line under each section saying how the claims
  were checked, and a list of candidate strengths that neither rival appears to have.
- **The reports were audited before the judges saw them.** The organiser (Claude Mythos 5.2, which did not score)
  checked the claims that move scores against the code and GitHub, ran Tenant's tests, and re-added every judge's
  arithmetic. All four cards add up.
- **Codex ran on `gpt-5.6-sol`.** The model the Codex CLI is configured for needs a newer CLI than the one
  installed.

**Caveats**

- The judges all read the same three reports, so their agreement mostly shows how consistent the reports are.
  Judges A, B and C made 14, 17 and 8 checks of their own against the code. Judge D could make none.
- Judge A is the same model as the researchers.
- Anchoring keeps changes tied to evidence, but it carries forward anything the earlier cards misjudged.
- Where the Tenant report says "no change" it does not describe the capability again. Judge D saw nothing else,
  and its Tenant scores on those rows are the lowest of the four.
- Tenant's local test counts are not like for like with earlier runs, which did not record how they counted.

## Scores (average of judges A, B and C)

A change from 2026-11-13 is shown in brackets. No bracket means no change. The last column is Tenant's score from
each judge, in the order A, B, C, D.

| # | Capability | Tenant | OpenClaw | Hermes | Tenant by judge |
|---|---|---|---|---|---|
| 1 | Messaging channels | 3.7 | 10 | 9 | 4 · 3 · 4 · 4 |
| 2 | Running commands (shell, files, background jobs) | 6.3 | 9 | 9 | 6 · 6 · 7 · 5 |
| 3 | Browser & computer control | 4.7 | 9 | 8.3 | 5 · 4 · 5 · 5 |
| 4 | Memory & personalization | 7.7 | 8.3 | 6 | 8 · 7 · 8 · 6 |
| 5 | Extensibility (skills, plugins, MCP) | 5.7 | 8.7 | 8.7 | 6 · 5 · 6 · 5 |
| 6 | Autonomy & scheduling | 6 | 9 | 8 | 6 · 6 · 6 · 6 |
| 7 | Multi-agent / delegation | 7.3 (+1.7) | 8 | 8.3 (+0.3) | 7 · 7 · 8 · 8 |
| 8 | Model choice & local LLMs | 8 | 9 | 8.7 | 8 · 8 · 8 · 6 |
| 9 | Security & safe defaults | **6.7** | 3.7 | 4 | 7 · 6 · 7 · 7 |
| 10 | Monitoring & operations | **8.7** | 8 | 7.3 | 8 · 9 · 9 · 8 |
| 11 | Install & cross-platform | 6.3 (+2.3) | 8.3 (+0.3) | 8.3 | 6 · 6 · 7 · 6 |
| 12 | Engineering quality & reliability | **7.3** | 5 (−0.3) | 5.3 (+0.3) | 8 · 7 · 7 · 7 |
| 13 | Docs, community & ecosystem | 4.3 (+1.0) | 9 | 9 | 4 · 4 · 5 · 5 |
| 14 | Self-improvement loop | 5 | 7.7 | 7.7 | 5 · 5 · 5 · 5 |
| | **Simple average** | **6.26** (+0.36) | **8.05** | **7.69** (+0.05) | |

Each judge's overall score uses their own weighting. Last run's figure is in brackets.

| Judge | Tenant | OpenClaw | Hermes |
|---|---|---|---|
| A: power user (Opus 5.5) | 6.22 (6.11) | 8.45 (8.45) | 7.88 (7.84) |
| B: security & reliability (Fable 5.2) | **6.49** (6.40) | 6.42 (6.42) | 6.30 (6.10) |
| C: newcomer's guide (Codex) | 6.53 (6.25) | 7.73 (7.73) | 7.67 (7.53) |
| **Average of A, B and C (the tracked figure)** | **6.41** (6.18) | **7.53** (7.53) | **7.28** (7.24) |
| D: no lens, equal weights (DeepSeek) | 5.93 (5.93) | 8.00 (8.21) | 7.79 (8.07) |
| All four judges | 6.29 (6.13) | 7.65 (7.70) | 7.41 (7.41) |

Judge C takes a little off each product for running cost and upkeep: 0.10 from Tenant (nothing last run), 0.20
from OpenClaw and 0.15 from Hermes.

**Three reviews side by side**

| | 2026-10-02 | 2026-11-13 | 2026-12-01 |
|---|---|---|---|
| Tenant | 5.66 | 6.18 | 6.41 |
| OpenClaw | 7.50 | 7.53 | 7.53 |
| Hermes | 7.14 | 7.24 | 7.28 |
| Tenant's distance to OpenClaw | 1.84 | 1.35 | 1.12 |
| Tenant's distance to Hermes | 1.48 | 1.06 | 0.87 |

Tenant's score on each capability across the three reviews:

| # | Capability | 2026-10-02 | 2026-11-13 | 2026-12-01 | Best rival now |
|---|---|---|---|---|---|
| 1 | Messaging channels | 3.7 | 3.7 | 3.7 | 10 |
| 2 | Running commands | 4.3 | 6.3 | 6.3 | 9 |
| 3 | Browser & computer control | 3.3 | 4.7 | 4.7 | 9 |
| 4 | Memory & personalization | 7.7 | 7.7 | 7.7 | 8.3 |
| 5 | Extensibility | 5.7 | 5.7 | 5.7 | 8.7 |
| 6 | Autonomy & scheduling | 6 | 6 | 6 | 9 |
| 7 | Multi-agent / delegation | 5.7 | 5.7 | 7.3 | 8.3 |
| 8 | Model choice & local LLMs | 7 | 8 | 8 | 9 |
| 9 | Security & safe defaults | 6.3 | 6.7 | 6.7 | 4 (Tenant leads) |
| 10 | Monitoring & operations | 8 | 8.7 | 8.7 | 8 (Tenant leads) |
| 11 | Install & cross-platform | 4.3 | 4 | 6.3 | 8.3 |
| 12 | Engineering quality & reliability | 7.3 | 7.3 | 7.3 | 5.3 (Tenant leads) |
| 13 | Docs, community & ecosystem | 2 | 3.3 | 4.3 | 9 |
| 14 | Self-improvement loop | 5 | 5 | 5 | 7.7 |

Channels, memory, extensibility, autonomy, engineering and the learning loop have the same score in all three
reviews.

## What changed since 2026-11-13

**Tenant** (490 commits, 36 merged pull requests, 20 tags in 18 days)

- **Anyone can install it.** The repo went public on about 2026-11-24. `v0.2.0` and `v0.3.0` are full releases.
  The documented one-liner answers 200 with no credentials (it was a 404). A release job installs, runs the
  service and updates on three OSes. It first ran on `v0.2.0-rc.7` and has been green on every release since.
- **Fleet shipped** (in `v0.2.0` and `v0.3.0`). One Tenant works on other machines through 11 `fleet_*` tools:
  run commands (also in the background), read and edit files, call any tool the machine serves, and push
  verified updates in rollouts with rollback. Approvals are kept per machine on the master. Each machine keeps a
  ceiling the master cannot lift and its own hash-chained audit log.
- **Security:** a way to run any command with no prompt through the read-only check was found and fixed. Process
  memory protection is on by default. Fleet and peer links use post-quantum TLS (ML-KEM-1024, ML-DSA-87).
- **Operations:** an Update page with release stages and self-restart, a fleet log, and live fleet update status.
- **Docs:** 56 pages, with frozen copies for `v0.2.0` and `v0.3.0`.
- **Also new:** a first-party 1Password plugin.
- **No change:** channels, PTY and code runner, browser actions, core memory, skills and MCP, event triggers,
  model presets, sub-agent workspaces and the learning loop. The learning-loop code is byte-identical for the
  third review running.
- **Tests:** CI is green on this commit on three OSes, with `-race` on Linux. The organiser's Windows run:
  4,389 top-level tests pass, 89 skip, 2 fail. Both failures come from starting the run in PowerShell and pass
  from Git Bash; see "Found along the way".
- **Against it:** `main` CI was red on 4 of 37 runs, one of them the `v0.2.0` release commit. The changelog gained
  22 "Fixed" or "Security" entries, several for defects that reached a release. None of the 36 pull requests had
  a reviewer.

**OpenClaw**

- No default changed: the sandbox is still off, and commands still run on the host with no prompt.
- Most of what was "main only" last time is now in stable: the Knowledge vault, PostgreSQL storage, the Skill
  Workshop plugin, and heartbeat folded into ordinary automations.
- One new high-severity advisory (2026-11-19): a restricted agent could apply config changes without approval and
  turn on host execution. The total is 723.
- Nine of the ten stable releases in the period fixed blocked, stuck or failed updates or starts. One updater
  defect shipped in three stable releases in a row.
- The backlog turned upward again: open issues 4,758 to 5,486, open pull requests 3,371 to 4,117.
- New in stable: a person can take over the agent's browser tab; setup checks the first provider key and installs
  a background service; Windows can run a native gateway.
- Breadth is flat: 33 channels, 186 plugin manifests, 76 model providers.

**Hermes**

- No default changed: commands still run on the host, approvals are still judged by a model, and plugins still
  load in-process.
- The reported case of auto-approved destructive commands was fixed, narrowly, in v0.23.2.
- One new high-severity CVE, fixed in v0.23.2. Stable still ships a browser build that lacks a fix for an
  actively exploited flaw, according to the project's own issue.
- Open bugs rose from 11,148 to 11,787. That is 5.7% in 18 days, against 40% in the six weeks before.
- Four stable patches shipped and none was mis-built. CI on `main` passed 23 of its last 24 decided runs.
- New: sub-agents that survive a gateway restart, and a first run that asks one question and needs no key.
- On `main`, not yet released: bundled chat adapters fall from 26 to 21, with two moved to an unsupported tier.

## Where Tenant wins

**Rows where it leads**

- **Security and safe defaults (6.7 against 3.7 and 4).** Neither rival moved a default in three reviews.
- **Monitoring and operations (8.7 against 8 and 7.3).** Judges B, C and D put Tenant first. Judge A has it level
  with OpenClaw.
- **Engineering quality (7.3 against 5 and 5.3).** Judges A, B and C put Tenant first. Judge D has it level with
  Hermes.
- **Under the security and reliability lens, Tenant is first overall** (6.49 against 6.42 and 6.30). The judge
  calls 0.07 level, not a lead.
- **Judge D puts Tenant first on multi-agent** (8 against 7 and 7), because of Fleet. The other three have it one
  behind.

**Wins over the rest**

Things Tenant does that neither rival does, or does clearly better than both. "Named by" is which judges listed
it. All are in `v0.3.0` unless marked.

| # | Win | Evidence | Comes from | Named by | Likely to last |
|---|---|---|---|---|---|
| 1 | Every sensitive action asks first, on every surface | Approvals default to ask; iMessage to deny; Discord exec and exec-capable cron are off | Default | A, B, C, D | Long. Both rivals chose the opposite on purpose |
| 2 | One agent working across machines, with limits each machine keeps | Fleet: a ceiling on the machine that the master cannot lift, an audit log written on the machine before each call, encrypted memory per machine, updates pushed in rollouts with rollback | Default once a fleet is set up | A, B, C, D | 1 to 12 months, depending on the judge. OpenClaw has most of the pieces |
| 3 | A record of what the agent did that shows tampering | Hash-chained Security log and `tenant security audit`, plus a second chained log on each fleet machine | Default | B, C, D | A year or more |
| 4 | An updater proven at every release | Verify, try, back up, swap, confirm, roll back; run on three OSes by the release job | Default | A, B | Short. OpenClaw is rebuilding its updater |
| 5 | Process memory protected from other programs of the same user | On for every command, no switch. The macOS part is unproven | Default | A, B, C, D | Until a rival copies it |
| 6 | Post-quantum pinned links between machines | ML-KEM-1024 and ML-DSA-87 for fleet and peers | Default for those links | A, B, C, D | Long, but it matters least today |
| 7 | Sensitive data tracked across tools | Text read from another machine comes back marked untrusted; quoting it outward asks first | Default | B | Long |
| 8 | A small supply chain | One static binary, no third-party code loaded in process | By design | B | As long as the design holds. It costs Tenant on extensibility |

Three cautions on this list:

- **Per-machine approvals are not unique.** The Tenant report said they were. Judge A found OpenClaw has exec
  approvals per node as well. What is unique in Fleet is in row 2 above. OpenClaw's commands on a node cannot
  run in the background, and its node upgrades are done by hand.
- **Fleet's proof on real machines is thin.** The repo has fix notes from real machines but no acceptance record.
  Three judges named Tenant's Fleet score among the ones they are least sure of.
- **Two candidates did not make the list.** The built-in release signature check is only in the betas. The lower
  token cost claimed on 2026-10-02 has still not been measured, and Judge C now charges Tenant for background
  jobs that call a model every 10 and 15 minutes by default.

**What each rival has that the other two do not**

- **OpenClaw:** native phone and watch apps that act as device nodes; 33 channels with phone calls and meetings; a
  long-term-support release line with security fixes; PostgreSQL as a supported store; event triggers from
  webhooks, mail and MCP servers.
- **Hermes:** a desktop for the agent that a person can take over; browser sign-in through a password manager
  without the model seeing the password; prices and spend limits on paid MCP tools; a plugin catalog pinned to
  commit hashes with data-flow notes on each entry; a managed local model runtime; Microsoft Store and Termux
  installs.

## Gaps

Every row where Tenant is behind, largest first. Scores are the average of judges A, B and C.

| Gap | 2026-10-02 | 2026-11-13 | Now | What is missing | Smallest change worth a point | Tracked as | Status in Jira |
|---|---|---|---|---|---|---|---|
| Channels | 3.7 vs 10 | 3.7 vs 10 | 3.7 vs 10 | Telegram, Slack, WhatsApp, Signal, email, voice, mobile | Telegram or Slack with the approval buttons Discord has | TEN-494 | To do. Four tickets, none started |
| Docs, community, ecosystem | 2 vs 9 | 3.3 vs 9 | 4.3 vs 9 | Users, issues, outside review; no contributing guide or templates | A contributing guide and templates, then one outside review or the first outside issues answered | TEN-576 (new), TEN-442 | To do. Three tickets filed (TEN-585 to TEN-587); the contributing guide is TEN-448. TEN-449 still says "to do" though the repo is public |
| Browser & computer control | 3.3 vs 9 | 4.7 vs 9 | 4.7 vs 9 | Clicks at coordinates, full-page views, desktop control, human takeover | Click and type at coordinates on the screenshot the model already sees | TEN-574 (new) | To do. Three tickets filed (TEN-579 to TEN-581). TEN-493 is done for what the model sees |
| Extensibility | 5.7 vs 8.7 | 5.7 vs 8.7 | 5.7 vs 8.7 | Bundled skill scripts do not run; no way to install community skills | Run skill scripts through the existing approval and sandbox path | TEN-496 | To do. TEN-590 and TEN-591 filed |
| Autonomy & scheduling | 6 vs 9 | 6 vs 9 | 6 vs 9 | Webhook, mail and file triggers; delivery beyond Discord; a watchdog | One authenticated webhook trigger for cron jobs | TEN-497 | To do. TEN-593 and TEN-594 filed |
| Running commands | 4.3 vs 9 | 6.3 vs 9 | 6.3 vs 9 | PTY, a code runner, multi-line input, background jobs inside the sandbox | A PTY mode, or background jobs under the container backend | TEN-575 (new) | To do. Three tickets filed (TEN-582 to TEN-584). TEN-488 is done |
| Self-improvement loop | 5 vs 7.7 | 5 vs 7.7 | 5 vs 7.7 | A loop that changes skills by itself with undo; outcome scoring | Ship the missing fitness baseline so the existing gated loop can run | TEN-496 | To do. TEN-592 filed; the baseline is TEN-452 |
| Install & cross-platform | 4.3 vs 8.3 | 4 vs 8.3 | 6.3 vs 8.3 | Homebrew, a Docker image, packages, macOS notarisation | A Homebrew tap and a Docker image from the release job | TEN-495 | In progress. 9 done, 1 in progress, 3 to do (notarisation, update-system audit, real-machine acceptance). TEN-596 and TEN-597 filed |
| Model choice & local LLMs | 7 vs 9 | 8 vs 9 | 8 vs 9 | Presets for Gemini, OpenRouter, Bedrock, Vertex, Azure | Presets for OpenRouter and Gemini | TEN-577 (new) | To do. TEN-588 filed |
| Multi-agent / delegation | 5.7 vs 8 | 5.7 vs 8 | 7.3 vs 8.3 | A workspace per sub-agent; a default spend limit; a recorded fleet acceptance run | A git worktree per sub-agent, or a written record of one fleet round | TEN-530 / TEN-497 | TEN-530 open for docs and real-machine acceptance. TEN-598 and TEN-595 filed |
| Memory & personalization | 7.7 vs 8.3 | 7.7 vs 8.3 | 7.7 vs 8.3 | A vector index; an embedder that needs no separate service | Bundle a local embedder | TEN-577 (new) | To do. TEN-589 filed |

The Docker sandbox (TEN-453) has not moved since 2026-11-13: 4 tickets done, 11 in progress, 9 to do.

"Filed" means the ticket was created from this review on 2026-12-01. Before that, five of these eleven gaps had
no open ticket for the work that is left.

**What the judges named as the highest-leverage next steps**

| Judge | First | Second | Third |
|---|---|---|---|
| A: power user | Channels | Browser and computer control | Running commands (PTY, code runner) |
| B: security & reliability | Background jobs inside the sandbox, then a PTY | Skill scripts through the approval path | A webhook trigger and a watchdog |
| C: newcomer's guide | Channels | Community and outside validation | Package and container installs |
| D: no lens | A skills registry or plugin story | Channels | Community |

1. **Channels** (judges A, C and D). Top of the list for the third review running, with no work started.
2. **Outside users and an outside review** (judges B, C and D). The repo is public, so this is now possible.
3. **Running commands in depth** (judges A and B): a PTY, and background jobs that work inside the sandbox. Judge
   B's point is that today a user who wants confinement loses long-running work.
4. **Skills that run and can be installed** (judges A, B and D).

Judge B adds that the rows Tenant already leads are where its points are. One more point on security is worth
more under that lens than closing any gap above. The route is unchanged from last time: choose the container for
cron and for fleet machines by default when an engine is present, finish the Linux container work, and get one
outside review.

## Where the judges split

No score was more than 2 apart, so nothing went to the referee. Five were exactly 2 apart:

| Score | A | B | C | D | Why they differ |
|---|---|---|---|---|---|
| Running commands: Tenant | 6 | 6 | 7 | 5 | D counted "runs on the host by default" here. The rubric charges that to security |
| Memory: Tenant | 8 | 7 | 8 | 6 | D had only a short "no change" section to read |
| Model choice: Tenant | 8 | 8 | 8 | 6 | The same. The report did not repeat Tenant's handling of local models |
| Multi-agent: Hermes | 8 | 8 | 9 | 7 | C credits sub-agents that survive a restart. D marks down the lack of control across machines |
| Engineering: Hermes | 5 | 5 | 6 | 7 | C and D credit four clean releases and slower bug growth. A and B hold the referee's 5 because bugs still rose |

**How the four models differed**

- **Opus (A)** moved least: three Tenant scores and one ruling, for +0.11.
- **Fable (B)** moved the same three scores and is the only judge with Tenant first overall. It also read the
  fleet approval code and the updater itself and found the secret-path gap below.
- **Codex (C)** moved most among the anchored judges, seven scores including four of the rivals', and is the
  kindest to Tenant on Fleet (8), install (7) and docs (5). It is also the only judge to charge Tenant for
  background model calls.
- **DeepSeek (D)** gave Tenant the same total as last run (83 of 140) but from different rows: higher on Fleet,
  install, docs, security and the learning loop, lower on seven others, most of all the three rows above. It
  marked both rivals down from last run.
- **All four agree** on autonomy (6, 9, 8), on Tenant's learning loop (5), and within a point on security.

## Found along the way

These are not scores, but they came out of the checks and need attention.

- **A fleet machine's secret list misses accounts whose home is not under `/home`.** Found by Judge B and confirmed
  by the organiser in the code, not by running it. The list of refused paths is built from `/root`, the service's
  own home and the folders under `/home` (`cmd/tenant/childmux.go:302-332`). An account with its home elsewhere,
  such as `/var/lib/jenkins`, has its `.ssh`, `.aws` and `.kube` outside the list. The machine's Tenant runs as
  root by default and `fleet_read` from the master's terminal or dashboard needs no approval, so the master's
  agent could read such a key. The text comes back marked sensitive, so sending it onward still asks. TEN-599; a fix is in progress.
- **The Latest release checks less than the betas.** On `v0.3.0` a plain `tenant update` verifies the checksum, and
  the signature only if cosign is installed. The built-in key check is only in `v0.4.0-beta.2`. TEN-600.
- **Two fleet defaults got looser.** A one-time code alone now confirms a new machine. A new machine also starts
  with the master's approval modes and its saved "always" rules, which then apply as root or SYSTEM. Both were
  chosen on purpose in November, so this is filed as a decision to record: TEN-601.
- **Cron is still not confined by default, and team runs still have no default spending limit.** Both carried
  over from 2026-11-13. One mitigation was missed last time: cron jobs that can run commands are off until
  `cron.allow_exec` is set. TEN-602 and TEN-603.
- **Tenant's fixed token cost is still unrecorded**, for the third review. No command prints the prompt size.
  TEN-604.
- **Read-only git commands run what a folder's config names.** `git status`, `git diff` and `git log -p` skip the
  prompt, and a hostile `.git/config` in a folder the model chooses can make git start a program. The code lists
  this as a known limit. From Judge B's card. TEN-607.
- **Two tests depend on the shell they are started from on Windows.** `TestBashCompletionParses` and
  `TestLoggingEndToEnd` fail when the suite is started from PowerShell and pass from Git Bash and in CI. TEN-605.
- **Process.** Admins are not bound by the required checks on `main`, no pull request had a reviewer, and there
  were 20 tags in 18 days. The Docker sandbox workstream did not move. TEN-587.
- **Stale text.** 21 code comments cite `docs/plans/gap6-fleet-plan.md`, which is not in the repo. The README
  names only Seatbelt as a sandbox. The GitHub description still says "MCP framework in GO". Two messages still
  call the container backend "planned" (`cmd/tenant/execprofiles.go:431-434`, `internal/sandbox/sandbox.go:375`).
  A comment says fleet has ten tools; it has eleven (`cmd/tenant/fleettools.go:442`). TEN-606.

**Corrections to the 2026-11-13 record** (the old files are left as they were)

- Tenant has never had CodeQL. Its security workflow is govulncheck, gofmt, a docs check and gitleaks.
- The read-only command check described as working on 2026-11-13 could be bypassed at the time.
- An install script taken from the pre-release `v0.2.0-rc.2` installed `v0.1.0`.
- Read-only commands never skipped the prompt on Discord: its exec mode is off by default and refuses first.
- The Hermes report left out three features for managing several machines that already existed.
- OpenClaw's "fleet management removed" was right about that feature but understated what its paired nodes do.

## Next review

Re-run the same method against the same 14 capabilities and the same rubric file. Keep each lens on the same
model, keep A, B and C anchored to their cards from this run, and keep Judge D unanchored. Two fixes to make:

- Every section of every evidence report should describe the capability in full, even where nothing changed, so
  a judge that reads nothing else has the whole picture.
- Record how the local test run was started and how its tests were counted.

Add a new dated folder next to this one and a row to [the index](../README.md).
