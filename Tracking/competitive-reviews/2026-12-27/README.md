# Competitive review: Tenant vs OpenClaw vs Hermes Agent (2026-12-27)

**Overall (average of judges A, B and C, with the referee's one ruling): Tenant 6.4 · OpenClaw 7.6 · Hermes 7.2.**
On 2026-12-08 it was 6.5 · 7.5 · 7.2, and on 2026-12-01 it was 6.4 · 7.5 · 7.3. Tenant fell 0.10 (6.48 to
6.38). The product did not get worse: the way it is scored went back to normal. Last time Tenant's `main` was
scored as the release because the owner was cutting it that day. This time every product is scored at its stable
release, and Tenant's stable `v0.4.2` is 17 days old, with 626 commits waiting in five release candidates. So
the judges scored close to what they scored on 2026-12-08, plus a working Linux container and three records of
real-machine runs, less a point on security: about ten faults are now known in `v0.4.2` and are fixed only in
the release candidates. Tenant is still third, 1.19 behind OpenClaw (1.02 last time) and 0.80 behind Hermes
(0.68). Judges A and B both name the same next step, and it needs no new code: cut a stable `v0.4.3`.

One score went to a referee, for the first time since 2026-11-13: OpenClaw's security, where the four judges
stood at 4, 3, 4 and 6. The referee ruled 4. That lifts OpenClaw's tracked figure from 7.48 to 7.56, and it
changes the order under the security and reliability lens: on the judge's own card Tenant is first by 0.19
(6.49 against 6.30); with the ruling OpenClaw is ahead by 0.06 (6.55).

## What was compared

- **Tenant:** stable **`v0.4.2`** (2026-12-10), which is what `releases/latest` and the documented one-liners
  install. Also read: `main` at `3c2b4c52` (2026-12-26), which is the same commit as the pre-release
  `v0.4.3-rc.5`. What is only in a release candidate counts for less than the same thing in a stable release.
  The repository was started again from one commit on 2026-12-08, so the hashes and pull request numbers of
  earlier reviews do not exist in it; pull requests are now #1 to #36.
- **OpenClaw:** stable **`v2026.12.21`** (2026-12-25), GitHub's "Latest". It is 16,535 commits ahead of
  `v2026.12.5`, which was scored last time; 16 stable releases came out in the 19 days between. npm's `latest`
  moved to `2026.12.22` on the day of the review, with no GitHub release; the report says it holds small
  changes and fixes only.
- **Hermes Agent** (Nous Research): stable **`v1.1.1`** (2026-12-24), ten stable releases and 10,586 commits
  after the `v1.0.0` scored last time.

## Method

The same as 2026-12-08, with the changes listed below.

1. Three researchers each wrote an evidence report on one product: [Tenant](dossier-tenant.md),
   [OpenClaw](dossier-openclaw.md) and [Hermes](dossier-hermes.md). Each has the same 14 sections, a table of
   defaults and a table of what changed since 2026-12-08. The reports carry no scores.
2. The organiser checked the reports before any judge saw them, ran Tenant's tests and wrote down what it
   found: [audit.md](audit.md). Nothing it checked failed.
3. Four judges scored all three products 1 to 10 on the same 14 capabilities, following
   [the rubric](rubric.md), each alone.
4. A [referee](referee.md) rules on any score where the judges are more than 2 points apart. One was.

| Judge | Lens | Model | Anchored | Own checks |
|---|---|---|---|---|
| [A](judge-A.md) | Power user: the most capable agent today | Claude Opus 5.6 (was Opus 5.5) | Yes | 24 |
| [B](judge-B.md) | Security and reliability: a home server left unattended | Claude Fable 5.2 | Yes | 29 |
| [C](judge-C.md) | Newcomer's guide: choosing one to self-host today | OpenAI `gpt-5.6-sol`, through Codex (was Claude Sonnet 5.5) | Yes, to the Sonnet card | 25 |
| [D](judge-D.md) | None, equal weights | Mistral 5 Flash on the DGX ring, run inside Tenant (was DeepSeek V4.1 Flash) | No | 45 |
| [Referee](referee.md) | One cell only | Claude Sonnet 5.6 | No | see the ruling |

The organiser is Claude Mythos 5.2. It did not score, no judge and no referee ran on that model, and its part
was the audit, the arithmetic and this summary.

**How the judges were kept apart**

- Each anchored judge had a private folder holding only its brief and its own 2026-12-08 card. Judge D got no
  earlier card and a rubric without the section on anchoring.
- All four judges read copies of Tenant's code from which the earlier reviews, and four plan documents that
  quote earlier scores, had been removed. On 2026-12-08 only Judge D's copy was cleaned.
- The four ran at the same time. Each card was moved out of the shared workspace as soon as it was written;
  the first three sat there for under a minute each.
- Judge D ran on a different file system, inside its own Tenant. Judge C ran in a read-only sandbox with no
  network.
- Afterwards the organiser read back every tool call or command of all four judges (28, 31, 49 and 33) and of
  the referee. None opened another judge's folder, the organiser's files or an earlier review.
- The referee was given the four scores for its one cell and each judge's own words for that cell, and
  nothing else from the cards.

**Changes to the method this run**

- **Every product is scored at its stable release.** This is the rubric's rule 1 as it was applied on
  2026-12-01. On 2026-12-08 Tenant's `main` was scored as the release at the owner's request. So the 2026-12-08
  row and this one are not like for like for Tenant, in opposite directions.
- **Three judges changed model.** Lens A ran on Opus 5.6 (Opus 5.5 before). Lens C went back to Codex, which
  could sign in again, and is anchored to the card Sonnet 5.5 wrote for it last time. Judge D is Mistral 5
  Flash, because that is what the DGX ring now serves; it was DeepSeek on the three runs before. Only Judge B
  is the same model as last time.
- **Judge D inside Tenant, with the follow-ups from last time done.** Tenant was built from the commit under
  review and run on Linux (WSL2). Its tokens are counted (Tenant records them for vLLM since `v0.4.2`): 11 model
  steps, 1,023,698 prompt tokens and 48,971 completion tokens in 29 minutes 53 seconds. The limit on a tool
  result was raised from 4,000 to 20,000 tokens. Its file tools could write only to the card's folder, a script
  denied every other request, and the one request it made was the card.
- **The whole audit was written before the judges started.** The part added afterwards is marked.
- **Tenant's tests ran on Linux**, not on Windows as before: 113 packages, 101 pass, 12 have no tests, none
  fail; 6,041 top-level tests pass, 149 skip, 0 fail. That is the release candidate, not the stable release.

**Caveats**

- **The referee's ruling changes one lens's order.** See "The refereed score". Both figures are given
  wherever it matters.
- **Anchoring crossed a change of model twice** (lenses A and C), so a moved cell can be the new model's
  reading as much as new evidence. Judge A corrected two of its own earlier credits.
- **Judge A is the same model as the three researchers** (Opus 5.6).
- **Judge D is one run of a different model from before**, so its row in the index is not like for like with
  the three before it. It did not use git on the rival clones, so it never compared them with the tags scored
  last time.
- **Nobody ran any of the three products.** Tenant's list of faults in `v0.4.2` comes from its own changelog;
  the judges read between two and five of the ten in the stable source. Judge A notes that Tenant's changelog is
  unusually open about its faults, that the rivals publish less about theirs, and that this costs Tenant
  under rule 1.
- The "unique strengths" lists in the OpenClaw and Hermes reports were written against the 2026-12-08 reports
  on the other products. The audit note told the judges so.

## Scores (average of judges A, B and C)

A change from 2026-12-08 is shown in brackets. No bracket means no change. The last column is Tenant's score
from each judge, in the order A, B, C, D.

| # | Capability | Tenant | OpenClaw | Hermes | Tenant by judge |
|---|---|---|---|---|---|
| 1 | Messaging channels | 3.7 | 10 | 9 | 4 · 3 · 4 · 4 |
| 2 | Running commands (shell, files, background jobs) | 7.7 (+0.3) | 9 | 9 | 7 · 8 · 8 · 7 |
| 3 | Browser & computer control | 6 (−0.3) | 9 | 8.7 (+0.3) | 6 · 6 · 6 · 5 |
| 4 | Memory & personalization | 7.3 (−0.3) | 8.3 (+0.3) | 6 | 7 · 7 · 8 · 7 |
| 5 | Extensibility (skills, plugins, MCP) | 5.7 | 8.7 | 8.7 | 6 · 5 · 6 · 6 |
| 6 | Autonomy & scheduling | 6 | 9 | 8 | 6 · 6 · 6 · 6 |
| 7 | Multi-agent / delegation | 7.3 | 8 | 8.3 | 7 · 7 · 8 · 9 |
| 8 | Model choice & local LLMs | 7.7 (−0.3) | 9 | 8.7 | 7 · 8 · 8 · 6 |
| 9 | Security & safe defaults | **6** (−0.7) | 4† (+0.3) | 4 | 6 · 6 · 6 · 8 |
| 10 | Monitoring & operations | **8.7** | 7.7 (−0.3) | 7.3 | 8 · 9 · 9 · 8 |
| 11 | Install & cross-platform | 6.3 | 8.3 | 8.3 | 6 · 6 · 7 · 7 |
| 12 | Engineering quality & reliability | **6.3** | 4.7 | 4.3 (−0.3) | 7 · 6 · 6 · 7 |
| 13 | Docs, community & ecosystem | 4.3 | 9 | 9 | 4 · 4 · 5 · 3 |
| 14 | Self-improvement loop | 5.3 (+0.3) | 7.7 | 7.7 | 5 · 5 · 6 · 5 |
| | **Simple average** | **6.31** (−0.07) | **8.02** (+0.02) | **7.64** | |

† Referee ruling. The judges' own average for OpenClaw's security was 3.7, the same as last time; see "The
refereed score".

Each judge's overall score uses their own weighting. Last run's figure is in brackets.

| Judge | Tenant | OpenClaw | Hermes |
|---|---|---|---|
| A: power user (Opus 5.6) | 6.19 (6.50) | 8.41 (8.41) | 7.94 (7.88) |
| B: security & reliability (Fable 5.2) | **6.49** (6.41) | 6.30 (6.37) | 6.10 (6.10) |
| C: newcomer's guide (Codex; Sonnet 5.5 last run) | 6.45 (6.53) | 7.73 (7.73) | 7.50 (7.50) |
| Average of A, B and C, as the judges scored | 6.38 | 7.48 | 7.18 |
| **With the referee's ruling (the tracked figure)** | **6.38** (6.48) | **7.56** (7.50) | **7.18** (7.16) |
| D: no lens, equal weights (Mistral 5 Flash; DeepSeek last run) | 6.29 (6.36) | 8.43 (7.86) | 7.79 (7.29) |
| All four judges, as scored | 6.36 (6.45) | 7.72 (7.59) | 7.33 (7.19) |

The ruling touches one card. On Judge B's weights, where security is 25 of 100, OpenClaw at 4 is 6.55, not
6.30. Tenant's own figure moved for three reasons that pull in different directions. Judge A took four points
off (browser, memory, models, security) and lost 0.31. Judge C took one off security and gave one for the
improvement loop, and lost 0.08. Judge B gave one for the Linux container and gained 0.08.

**Five reviews side by side**

| | 2026-10-02 | 2026-11-13 | 2026-12-01 | 2026-12-08 | 2026-12-27 |
|---|---|---|---|---|---|
| Tenant | 5.66 | 6.18 | 6.41 | 6.48 | 6.38 |
| OpenClaw | 7.50 | 7.53 | 7.53 | 7.50 | 7.56 |
| Hermes | 7.14 | 7.24 | 7.28 | 7.16 | 7.18 |
| Tenant's distance to OpenClaw | 1.84 | 1.35 | 1.12 | 1.02 | 1.19 |
| Tenant's distance to Hermes | 1.48 | 1.06 | 0.87 | 0.68 | 0.80 |

Tenant's score on each capability across the five reviews:

| # | Capability | 2026-10-02 | 2026-11-13 | 2026-12-01 | 2026-12-08 | 2026-12-27 | Best rival now |
|---|---|---|---|---|---|---|---|
| 1 | Messaging channels | 3.7 | 3.7 | 3.7 | 3.7 | 3.7 | 10 |
| 2 | Running commands | 4.3 | 6.3 | 6.3 | 7.3 | 7.7 | 9 |
| 3 | Browser & computer control | 3.3 | 4.7 | 4.7 | 6.3 | 6 | 9 |
| 4 | Memory & personalization | 7.7 | 7.7 | 7.7 | 7.7 | 7.3 | 8.3 |
| 5 | Extensibility | 5.7 | 5.7 | 5.7 | 5.7 | 5.7 | 8.7 |
| 6 | Autonomy & scheduling | 6 | 6 | 6 | 6 | 6 | 9 |
| 7 | Multi-agent / delegation | 5.7 | 5.7 | 7.3 | 7.3 | 7.3 | 8.3 |
| 8 | Model choice & local LLMs | 7 | 8 | 8 | 8 | 7.7 | 9 |
| 9 | Security & safe defaults | 6.3 | 6.7 | 6.7 | 6.7 | 6 | 4 (Tenant leads) |
| 10 | Monitoring & operations | 8 | 8.7 | 8.7 | 8.7 | 8.7 | 7.7 (Tenant leads) |
| 11 | Install & cross-platform | 4.3 | 4 | 6.3 | 6.3 | 6.3 | 8.3 |
| 12 | Engineering quality & reliability | 7.3 | 7.3 | 7.3 | 6.3 | 6.3 | 4.7 (Tenant leads) |
| 13 | Docs, community & ecosystem | 2 | 3.3 | 4.3 | 4.3 | 4.3 | 9 |
| 14 | Self-improvement loop | 5 | 5 | 5 | 5 | 5.3 | 7.7 |

Channels, extensibility and autonomy have the same score in all five reviews. For all three, the work the
judges asked for last time now exists (a Telegram relay, skill scripts that run, a webhook trigger) and is in
release candidates only.

## What changed since 2026-12-08

**Tenant** (678 commits since the repository's first commit: 52 up to `v0.4.2`, 626 after it; 35 merged pull
requests; one stable release and six pre-releases)

In the stable `v0.4.2`:

- **The container sandbox works on a Docker Engine installed directly on Linux**, and on rootless Docker. Last
  time this was the open fault that left Linux with no working sandbox. Judge B gave its point for it.
- **Three acceptance records on real machines**: a fleet round on three machines (fifteen minutes), an update
  with rollback and forward on a Mac, and a denied computer-use request on Windows 11.
- **The first machine-checked security decisions**: three small rules proven by a verifier in CI (container
  user ids, the ceiling a fleet machine keeps, no typing into a terminal). `main` has nine.
- **Token counts for OpenAI-compatible servers**, the first stable release that carries a signature, safer
  updates (a wait on first run, a downgrade guard), and computer use that refuses the Run dialog and Task
  Scheduler.
- **Process**: no commit reached `main` outside a pull request (five did last time), and the required checks
  now bind administrators. Still no review on any of the 35 pull requests, and two very large ones merged
  within 72 and 44 minutes of being opened.

In release candidates only (`v0.4.3-rc.1` to `rc.5`):

- **A Telegram relay** with approval buttons, and `deliver`, which sends job and goal results to Discord or
  Telegram. No run against the real service is on record.
- **Skill scripts that run**, a built-in script interpreter (`tool_script`), and changed connector tools held
  for approval.
- **A webhook that starts a job**, settings and powers per job, jobs on fleet machines, and a clean
  conversation for every run.
- **macOS commands sandboxed and enforcing by default.** Linux, Windows and fleet machines still run on the
  host by default.
- **Screens of fleet machines reach the model**, and computer use works on a strict model server.
- **OpenRouter and Gemini presets**, and the Claude Code backend cut off from the CLI's own tools.
- **An improvement loop that measures a change on the user's own work** and keeps it only if it helps, with
  improvement per scheduled job. It is in `rc.5` only, one day old and off until a pace is set. The one result
  on record is one kept change in 18 loops.
- **Fixes for about ten security faults that are in `v0.4.2`.** See "Found along the way".

**OpenClaw** (16 stable releases, 16,535 commits)

- **Automatic memory quarantine was removed**, which ends the defect that hid users' memory files and drops a
  protection against planted memory. **Dreaming**, the default-on memory consolidation job, was removed with no
  replacement. The 12.21 release notes carry both only as pull request numbers.
- **Tightened**: commands that cannot be inspected are refused in every mode, approvals are bound to the
  program that really runs, lowering a person's role stops their running work, pairing no longer makes the
  sender the owner, and a LAN binding with authentication off is refused. No default moved: host commands still
  run with no prompt and no sandbox, for the fifth review.
- **Automation reviews** are on by default and offer a script or better instructions for a job. A Systems
  overview shows load per machine, and saved SSH machines can run foreground commands.
- **Reliability**: 15 of the 16 stable releases fix an update, upgrade or start failure. Reports of a
  corrupted state database continue (one install restarted 8,190 times in 35 hours), and one fix is reported
  missing from the extended-stable line. Open issues rose from 5,806 to 6,589.

**Hermes Agent** (10 stable releases, 10,586 commits)

- **The open P1 from last time is fixed**: `browser_exec` now passes an approval gate. A turn typed in a local
  session still gets no prompt, and the script runs on the host.
- **Plugins now update themselves by default**, and still load in-process. Goals run up to 250 turns (20
  before), sub-agents still have no step cap, and the new cost ceiling is off.
- **New**: live voice on four engines, mobile apps in both stores, computer use in batches of up to 16 steps,
  `hermes machines` for saved SSH machines, a plugin SDK (beta), a list of revoked skills that reaches
  installed copies, and per-tool allow, ask and deny rules (empty by default).
- **Open**: a P1 where a repository's rule file can get a script run without asking, and a published flaw in
  the approval gate (`sed` writes) with its fix unmerged. The rewrite of the smart-approval rules is on `main`
  only.
- **Reliability**: six of the ten stable releases went out over a failed release run with waived tests, two
  shipped regressions, open bugs rose from 12,106 to 13,712 and open P1s from 8 to 23.

## Where Tenant wins

**Rows where it leads**

- **Security and safe defaults (6 against 4 and 4).** All four judges put Tenant first, by two points or more.
  It lost 0.7 here: judges A and C each took a point for the faults in `v0.4.2`, and Judge B held its 6.
- **Monitoring and operations (8.7 against 7.7 and 7.3).** Judges B, C and D put Tenant first; A has it level
  with OpenClaw. The lead grew because Judge B took a point from OpenClaw for update failures and the
  state-database reports.
- **Engineering quality (6.3 against 4.7 and 4.3).** All four judges put Tenant first. Judge B wrote last time
  that 7 would be fair again if the release was left to sit; it held 6, because letting it sit showed what was
  in it.
- **Judge D puts Tenant first on multi-agent** (9 against 8 and 8), because of Fleet, and lists that cell as
  the one it is least sure of.
- **Under the security and reliability lens Tenant is first on the judge's own card** (6.49 against 6.30 and
  6.10), and second by 0.06 with the referee's ruling.

**Wins over the rest**

What Tenant does that neither rival does, or does clearly better than both, as the judges ranked them.

| Win | Named by | Where it comes from | How long the judges expect it to last |
|---|---|---|---|
| One agent running many machines: enrollment, a ceiling each machine keeps that its master cannot lift, signed updates that are tried, confirmed and rolled back | A, B, C, D (first for A and D) | Stable, once a fleet is set up. The record is one fifteen-minute round on three machines | 1 to 3 months (A), 6 to 12 months (B, C, D). Both rivals moved this way: Hermes updates saved machines from one page, OpenClaw's nodes update themselves |
| Every dangerous action asks by default, and the dangerous tools are off until switched on | B, C (first for both), A, D | Stable default. Weakened in `v0.4.2` by the faults listed below | 9 to 18 months |
| A tamper-evident record of what the agent did: one documented event store, a hash-chained Security log, a chained audit log on each fleet machine | B, D | Stable default | A year or more (B), 3 to 6 months (D) |
| An updater that takes only a release signed with a built-in key, tries it and rolls back, with all seven release runs green | B, A | Stable default, proven on three real systems | Medium. Both rivals have open update failures |
| Security decisions proven by a program verifier in CI | B, C, D | Three in stable, nine in the release candidates | 6 to 12 months. It covers small functions only |
| Computer use that asks per action and refuses terminals | A, B, D | Stable, but an option that is off by default | About 3 months |
| Background jobs in a container that cannot outlive the agent | B, C, A | Stable option (needs a container profile). Now works on Linux | Until a rival ties a sandbox's life to the agent's |
| An improvement loop that keeps a change only after repeated runs on the user's own tasks | A (second), C | `rc.5` only, off by default, one reported gain | 3 to 6 months, if it ships and shows more gains |
| Private-data tracking across tools, process memory protection, post-quantum pinned links between machines, a small supply chain with nothing that updates itself | B, C, A | Stable defaults | Long. Judge B notes the supply-chain lead grew, since Hermes turned on self-updating plugins |

What the rivals do that Tenant does not:

- **OpenClaw:** reach (33 channels, telephony, meetings, phone and watch apps); the widest set of triggers,
  with reviews that offer to turn a job into a script; an extended-stable release line; 78 provider plugins and
  guided local-model setup; shared installs where lowering a person's role stops their work.
- **Hermes:** browser sign-in from a password manager without the model seeing the password; computer use on
  all three desktop systems with a takeover screen; a default guard that stops unattended turns from merging,
  releasing or pushing to the default branch; a revocation list that reaches installed skills; 250-turn goals
  that wait out a lost network.

## Gaps

Every row where Tenant is behind, largest first. Scores are the average of judges A, B and C.

| Gap | 2026-12-01 | 2026-12-08 | Now | What is missing | Smallest change worth a point | Tracked as | Status in Jira (2026-12-27) |
|---|---|---|---|---|---|---|---|
| Channels | 3.7 vs 10 | 3.7 vs 10 | 3.7 vs 10 | Telegram in a stable release; Slack, WhatsApp, Signal, email, voice, mobile | Ship Telegram and `deliver` in a stable release, with one recorded run on the real service | TEN-494 | The channel seam, Telegram and `deliver` (TEN-525 to TEN-527) are done and sit in `rc.3`. Slack (TEN-528) is to do |
| Docs, community, ecosystem | 4.3 vs 9 | 4.3 vs 9 | 4.3 vs 9 | Users, outside contributors, outside review; a README that describes release-candidate features beside an installer that fetches `v0.4.2` | One outside issue or pull request answered, or one outside security review; a README that matches the stable release | TEN-576, TEN-442 | Community files (TEN-585) and the process decisions (TEN-587) are done. The outside review (TEN-586), TEN-448 and TEN-449 are to do |
| Browser & computer control | 4.7 vs 9 | 6.3 vs 9 | 6 vs 9 | Fleet screens and strict-server support in stable; Linux; clicks at a point, full-page views and human takeover in the browser tool | Release the two fixes, with one recorded fleet screen run | TEN-574 | In progress, with desktop control (TEN-580). Point clicks (TEN-579), takeover (TEN-581) and Linux (TEN-609) are to do |
| Extensibility | 5.7 vs 8.7 | 5.7 vs 8.7 | 5.7 vs 8.7 | Skill scripts in a stable release; a way to find and install community skills | Release skill scripts and held connector tools | TEN-496 | Skill scripts (TEN-590) are done and sit in `rc.3`. The marketplace (TEN-591) is to do |
| Autonomy & scheduling | 6 vs 9 | 6 vs 9 | 6 vs 9 | The webhook, per-job settings and clean runs in stable; mail, file and event triggers; a watchdog on every OS | Release the webhook and clean-conversation runs | TEN-497 | The webhook (TEN-593) is done and sits in `rc.3`. The watchdog (TEN-594) is to do |
| Self-improvement loop | 5 vs 7.7 | 5 vs 7.7 | 5.3 vs 7.7 | A loop in stable that works without setup and learns from recent work; published results | Release the loop with a simple guided start, and publish its run records | TEN-496 | TEN-592 and the baseline (TEN-452) still say to do; the loop of pull request #36 is in `rc.5` |
| Install & cross-platform | 6.3 vs 8.3 | 6.3 vs 8.3 | 6.3 vs 8.3 | Homebrew, a Docker image, packages, notarisation, a Linux service that survives logout | A Homebrew tap and a Docker image | TEN-495 | In progress. The downgrade guard (TEN-616) is done. TEN-539, TEN-567, TEN-596, TEN-597 and TEN-617 are to do |
| Running commands | 6.3 vs 9 | 7.3 vs 9 | 7.7 vs 9 | A PTY with full input; the script tools in stable | A PTY mode for `os_exec` | TEN-575 | In progress. The code runner, sandboxed background jobs and the Linux container fix (TEN-584, TEN-583, TEN-618) are done. The PTY is to do |
| Model choice & local LLMs | 8 vs 9 | 8 vs 9 | 7.7 vs 9 | A working Claude Code backend, OpenRouter and Gemini in stable; Bedrock, Vertex, Azure | Release the backend fix and the two presets | TEN-577 | The presets (TEN-588) are done and sit in `rc.3` |
| Memory & personalization | 7.7 vs 8.3 | 7.7 vs 8 | 7.3 vs 8.3 | Upkeep that works on every model server (fixed in `rc.3`); a bundled embedder; a vector index | Release the memory fixes | TEN-577 | TEN-589 is to do |
| Multi-agent / delegation | 7.3 vs 8.3 | 7.3 vs 8.3 | 7.3 vs 8.3 | A worktree per helper, default limits, the fleet timing fixes in stable | A git worktree per helper in team runs, plus the fleet fixes in a stable release | TEN-530, TEN-497 | The acceptance record (TEN-598) is done. TEN-552 and TEN-572 are in progress. TEN-595 and TEN-603 are to do |

**What each judge would do first**

| Judge | First | Second | Third |
|---|---|---|---|
| A: power user | Channels | Browser and computer use | Skill scripts and the webhook (tied) |
| B: security & reliability | Skill scripts in a stable release | The webhook and clean runs in a stable release, and a watchdog | One outside security review, and one user who is not the owner |
| C: newcomer's guide | Channels | Docs and community | Package installs and notarisation |
| D: no lens | Docs and community | Channels, starting with the Telegram relay that is already built | Skill scripts in a stable release |

1. **Cut a stable `v0.4.3`** (judges A and B, in so many words). Judge A counts eight rows it touches: 1, 3, 4,
   5, 6, 8, 9 and 14. Judge B counts seven of its eleven "smallest changes" as this one act, and notes that it
   also carries the fixes that hold security and engineering down, which are 45 of its 100 points. Judge B adds
   a warning: not by promoting `rc.5` on the day it was tagged, since the improvement loop in it is one day old.
2. **Channels** (judges A, C and D). Top of the list for the fifth review running. The first step is built
   this time; it needs a stable release and one recorded run against the real service. Slack is next.
3. **Outside users and an outside review** (judges B, C and D).
4. **A PTY** (judges A and B). The one large hole in running commands with no code yet.

## The refereed score

**OpenClaw, security and safe defaults: judges 4 · 3 · 4 · 6, ruling 4.**

- All four judges had the same facts: host commands run with no prompt, the sandbox is off, plugins run
  in-process, learned skills apply without review, and memory quarantine was removed; against that, the
  Gateway binds to loopback, unknown senders need pairing, and several permission paths were tightened.
- The [referee](referee.md) found no wrong fact on any card. The split is a reading of the rubric. Judge D's 6
  means "solid, with modest gaps", and no prompt and no sandbox on the host is not a modest gap; rule 2 says
  defaults count more than options. Its points in favour mostly guard who can reach the agent, not what the
  model does once it reads hostile text.
- Between 3 and 4 the referee took 4, because the front-door protections are on by default and this period's
  tightenings outweigh the one clear loosening. Judge B had called its own 3 "close to a 4".
- **Effect.** The tracked figure uses the ruling for every judge in it, so OpenClaw's row average is 4 (the
  judges' own was 3.7) and its tracked figure is 7.56 (7.48 without). On Judge B's card the ruling is worth
  0.25, which is more than Tenant's lead there. Judge B said as much about its own Tenant score: "One point
  here is 0.25, more than Tenant's lead."

## Where the judges split

Eight more scores were exactly 2 apart:

| Score | A | B | C | D | Why they differ |
|---|---|---|---|---|---|
| Multi-agent: Tenant | 7 | 7 | 8 | 9 | D scores the fleet design as leader class. A and B take off for the timing faults and the cut approval text in `v0.4.2`, and for a record of fifteen minutes. D lists this cell first among those it may have wrong |
| Model choice: Tenant | 7 | 8 | 8 | 6 | A and D mark down the Claude Code backend as shipped in stable and the presets that are release-candidate only. B and C held the anchor |
| Security: Tenant | 6 | 6 | 6 | 8 | The three anchored judges stand at 6 after the faults in `v0.4.2`. D weighs the asking defaults and the proven rules over those faults, as it did last time |
| Docs & community: Tenant | 4 | 4 | 5 | 3 | D charges zero stars, forks and issues in full. C credits the community files and versioned docs |
| Extensibility: OpenClaw | 9 | 8 | 9 | 10 | D counts 187 bundled plugins and a marketplace as best in class. B scores the supply chain those bring |
| Engineering: OpenClaw | 4 | 5 | 5 | 6 | A holds its 4 on the update pattern. D credits test investment and fast fixes |
| Engineering: Hermes | 4 | 4 | 5 | 6 | A and B weigh six stable releases over failed release runs and the rise in P1s. D credits tests and quick patches |
| Monitoring: Hermes | 7 | 7 | 8 | 6 | D marks down telemetry that is off by default and the open update P1s |

**How the four models differed**

- **Judge A (Opus 5.6)** moved six cells, more than any other anchored judge, and four of them took a point
  from Tenant. Two were corrections of its own earlier card: it had credited fleet screens that do not reach
  the model in `v0.4.2`, and memory upkeep that fails on some model servers.
- **Judge B (Fable 5.2)** moved three cells and none on security, where it found that each product's gains and
  losses came out about even.
- **Judge C (Codex)** moved two cells, both Tenant's, and was the only judge to give credit for the improvement
  loop while it is in a release candidate. It lists that as a cell a strict reading of rule 1 would leave alone.
- **Judge D (Mistral 5 Flash)** was the most generous to the rivals (10 for OpenClaw on extensibility, models
  and docs, where no other judge went above 9) and gave Tenant both its highest cell from any judge (9 for multi-agent) and its
  lowest (3 for docs and community). Unanchored, it still put the three products in the same order as the
  tracked figure.

## Found along the way

These are not scores, but they came out of the checks and need attention.

- **About ten security faults are in the stable `v0.4.2` and fixed only in release candidates.** Read in the
  `v0.4.2` source by at least one judge: the agent's scheduled-job tools (`cron_add` and three more) change the
  schedule without asking, from Discord and iMessage too (TEN-670); the Claude Code backend starts the CLI with
  its own tools, outside Tenant's approvals; a long fleet command is cut before it is shown for approval and
  then run whole. The rest rest on the changelog. There is no patch release for `v0.4.2`.
- **In `v0.4.2` any member of a Discord server the bot is in can start a turn by mentioning it**
  (`cmd/tenant/discordrelay.go:225`). Only attachments are held to the operator. The Tenant report says direct
  messages drive the agent and lists only the fault with approval cards. Found by Judge B.
- **In `v0.4.2` the job tools are marked as gated and their comments say they need the operator's approval,
  but the code does not ask** (`internal/plugins/cron/dispatch.go`). The changelog's account is right; the
  stable code misleads a reader. Found by judges A and B.
- **In `v0.4.2` a picture taken on a fleet machine never reaches the model** (`internal/fleet/gate.go:110-114`).
  Judge A's 2026-12-08 card had counted it as working but unrun.
- **The live container test is not part of `v0.4.2`.** The stable tree has no `sandbox-live.yml`; the "25 of
  25 cases" in its changelog were run by hand. Found by Judge B.
- **The README on `main` describes release-candidate features beside an install line that fetches `v0.4.2`**,
  and `ROADMAP.md` still lists Telegram as "Next". Found by the researcher and Judge C.
- **Corrections to the 2026-12-08 review**, from this run's researchers: the Tenant report said an operator
  could see spend, but streamed turns on OpenAI-compatible servers were stored as zero tokens until `v0.4.2`
  (TEN-626); the Hermes report said no command updates several machines, but Desktop's "Update all instances"
  was already in `v1.0.0`; the OpenClaw report's changelog line numbers for the 12.x releases did not exist at
  the tag.
- **Small errors in this run's reports**, found by the judges and confirmed by the organiser: OpenClaw's
  Systems page is not new (it is in the 12.5 docs; the overview is new); one Hermes line number is off by one;
  a Hermes job the user asked for can be saved without a card.
- **OpenClaw's npm `latest` is one release ahead of its GitHub "Latest"** (`2026.12.22`, no GitHub release).
- **The Jira connection used for the status column runs on an Atlassian endpoint that is to be removed on
  2027-03-01.**

## Next review

Re-run the same method against the same 14 capabilities and the same rubric file. Keep A, B and C anchored to
their cards from this run and Judge D unanchored. Things to settle or fix:

- **Say which release is scored.** If a stable `v0.4.3` is out, it is the like-for-like successor of this run.
- **Keep the judges' models fixed where possible**, or say plainly which changed. Three changed this time.
- **Have the Tenant researcher read each listed fault in the stable source**, not only in the changelog, so the
  judges do not have to.
- **Run the three researchers so that each sees the other two new reports** before writing "unique strengths".
- **Run Tenant's tests on Windows as well**, when the machine is free.
- **Give Judge D a git read of the rival clones' earlier tags**, or tell it to use the ones it has.

Add a new dated folder next to this one and a row to [the index](../README.md).
