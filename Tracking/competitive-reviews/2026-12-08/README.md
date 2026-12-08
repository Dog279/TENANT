# Competitive review: Tenant vs OpenClaw vs Hermes Agent (2026-12-08)

**Overall (average of judges A, B and C): Tenant 6.5 · OpenClaw 7.5 · Hermes 7.2.**
On 2026-12-01 it was 6.4 · 7.5 · 7.3, and on 2026-11-13 it was 6.2 · 7.5 · 7.2. Tenant gained 0.07 (6.41 to
6.48). Two rows rose: running commands by a point and browser and computer control by 1.7, on computer use, the
Python runner and background jobs inside the sandbox. Engineering quality fell a point with all four judges and
took back 0.12: the new features are days old, proven in the owner's lab only, and went in with no reviewer.
Tenant is still third, 1.02 behind OpenClaw and 0.68 behind Hermes, the closest it has been to either. Hermes
1.0 lost ground (7.28 to 7.16) on release quality. Under the security and reliability lens Tenant is first
again, by 0.04, which the judge calls level. Eleven of its fourteen scores did not move, and five have not moved
in four reviews.

## What was compared

- **Tenant:** `main` at `06786d0` (2026-12-08), one commit past the tag `v0.4.2-alpha.1`. The owner is cutting
  this commit as the next full release on the day of the review and asked that it be scored as the release, so
  nothing is marked down for being in a pre-release. When the evidence was gathered GitHub's "Latest" was still
  `v0.3.0` (2026-12-01), and the documented one-liner still installed that.
- **OpenClaw:** stable v2026.12.5 (2026-12-08). Repo checked at `1abac1334`, which is `main`, about 7,100 commits
  ahead of stable. Five stable releases came out in the week; one of them, v2026.12.1, was feature-sized.
- **Hermes Agent** (Nous Research): stable **v1.0.0** (2026-12-08), its first 1.0. Repo checked at `0cc9202e`,
  which is `main`, 112 commits ahead of the tag. Where they differ the tag was scored. `v0.23.6` came out on
  2026-12-02, a few hours after the last review's figures were taken, so 1.0 is two releases and 7,261 commits
  past what was scored then.

## Method

The same as 2026-12-01, with the changes listed below.

1. Three researchers each wrote an evidence report on one product: [Tenant](dossier-tenant.md),
   [OpenClaw](dossier-openclaw.md) and [Hermes](dossier-hermes.md). Each has the same 14 sections, a table of
   defaults and a table of what changed since 2026-12-01.
2. The organiser checked the reports before any judge saw them and wrote down what it found:
   [audit.md](audit.md).
3. Four judges scored all three products 1–10 on the same 14 capabilities, following [the rubric](rubric.md), each
   without seeing the others' cards.
4. A referee rules on any score where the judges are more than 2 points apart.

| Judge | Lens | Model | Anchored | Own checks |
|---|---|---|---|---|
| [A](judge-A.md) | Power user: the most capable agent today | Claude Opus 5.5 | Yes | 18 |
| [B](judge-B.md) | Security and reliability: a home server left unattended | Claude Fable 5.2 | Yes | 21 |
| [C](judge-C.md) | Newcomer's guide: choosing one to self-host today | Claude Sonnet 5.5 (was OpenAI `gpt-5.6-sol`, through Codex) | Yes, to the Codex card | 16 |
| [D](judge-D.md) | None, equal weights | DeepSeek V4.1 Flash on the DGX ring, run inside Tenant | No | 22 |

No score was more than 2 apart, so the referee did not run. Five were exactly 2 apart; see "Where the judges
split".

**Changes to the method this run**

- **Tenant's `main` is scored as the release.** The owner is cutting `06786d0` as the next full release today and
  asked for it. On 2026-12-01 a feature that was only in a pre-release counted for less. This time nothing of
  Tenant's is marked down for that. What still counts against a new feature is being off until switched on, and
  how well it has been proven on real machines.
- **Judge D can read the code, and Tenant ran it.** A `tenant serve` session built from the commit under review,
  with the DGX model behind it, was given the rubric, the audit note and the three reports in one message. The
  model used Tenant's own file and command tools to check claims. Commands were allowed for the session, and a
  script answered every request to write or delete with "deny" except the write of the card. Afterwards the
  organiser read all 33 commands back from the Security log: every one only reads. It worked on plain copies
  of the code with the earlier reviews taken out, so it saw no earlier scores.
- **The organiser's audit is a file** ([audit.md](audit.md)), given to every judge.
- **Every report section describes the capability in full**, also where nothing changed. This was the first fix
  asked for last time.
- **The local test run records how it was started and counted.** This was the second.
- **Judge C changed model.** The Codex CLI could not sign in, and the owner chose another model over waiting.
  Claude Sonnet 5.5 scored the lens, starting from the Codex card of 2026-12-01 and using its weights. Three of
  the four judges are now Claude models.

**Caveats**

- **The release that was scored did not exist yet.** At review time GitHub's Latest was still `v0.3.0` and the
  one-liner installed that. `main` was checked again at 20:20 UTC and was still `06786d0`.
- **Pull request #118 merged after the judges scored** (the container sandbox on a Docker Engine installed
  directly on Linux). It was open and in CI while the cards were written, and merged at 20:52 UTC with no
  reviewer. `main` is now `ab46e4a`, so the release will be one fix ahead of what was scored. That fix would not
  bring the engineering point back: the judges took the point for the age of the features and for process.
  Judges A and B list #118 as one reason among several, and Judge C does not list it for that row. It does
  answer half of what judges B and C name as the smallest change worth a point on running commands.
- **Hermes 1.0 was seven and a half hours old** when its figures were taken.
- **Judge C's cost step changed size.** It takes 0.20 off Hermes, where the Codex card took 0.15. With 0.15 the
  tracked Hermes figure would be 7.18, not 7.16.
- The judges all read the same three reports. Judge A is the same model as the researchers.
- Anchoring carries forward anything the earlier cards misjudged, and Judge C's anchor was written by another
  model.
- Judge D is one run. Tenant cuts each tool result to about 4,000 tokens for a local model, so it read files in
  slices.
- One part of [audit.md](audit.md) was written after the judges scored. It is marked.

## Scores (average of judges A, B and C)

A change from 2026-12-01 is shown in brackets. No bracket means no change. The last column is Tenant's score from
each judge, in the order A, B, C, D.

| # | Capability | Tenant | OpenClaw | Hermes | Tenant by judge |
|---|---|---|---|---|---|
| 1 | Messaging channels | 3.7 | 10 | 9 | 4 · 3 · 4 · 4 |
| 2 | Running commands (shell, files, background jobs) | 7.3 (+1.0) | 9 | 9 | 7 · 7 · 8 · 7 |
| 3 | Browser & computer control | 6.3 (+1.7) | 9 | 8.3 | 7 · 6 · 6 · 7 |
| 4 | Memory & personalization | 7.7 | 8 (−0.3) | 6 | 8 · 7 · 8 · 7 |
| 5 | Extensibility (skills, plugins, MCP) | 5.7 | 8.7 | 8.7 | 6 · 5 · 6 · 6 |
| 6 | Autonomy & scheduling | 6 | 9 | 8 | 6 · 6 · 6 · 6 |
| 7 | Multi-agent / delegation | 7.3 | 8 | 8.3 | 7 · 7 · 8 · 8 |
| 8 | Model choice & local LLMs | 8 | 9 | 8.7 | 8 · 8 · 8 · 7 |
| 9 | Security & safe defaults | **6.7** | 3.7 | 4 | 7 · 6 · 7 · 8 |
| 10 | Monitoring & operations | **8.7** | 8 | 7.3 | 8 · 9 · 9 · 9 |
| 11 | Install & cross-platform | 6.3 | 8.3 | 8.3 | 6 · 6 · 7 · 5 |
| 12 | Engineering quality & reliability | **6.3** (−1.0) | 4.7 (−0.3) | 4.7 (−0.7) | 7 · 6 · 6 · 6 |
| 13 | Docs, community & ecosystem | 4.3 | 9 | 9 | 4 · 4 · 5 · 4 |
| 14 | Self-improvement loop | 5 | 7.7 | 7.7 | 5 · 5 · 5 · 5 |
| | **Simple average** | **6.38** (+0.12) | **8.00** (−0.05) | **7.64** (−0.05) | |

Each judge's overall score uses their own weighting. Last run's figure is in brackets.

| Judge | Tenant | OpenClaw | Hermes |
|---|---|---|---|
| A: power user (Opus 5.5) | 6.50 (6.22) | 8.41 (8.45) | 7.88 (7.88) |
| B: security & reliability (Fable 5.2) | **6.41** (6.49) | 6.37 (6.42) | 6.10 (6.30) |
| C: newcomer's guide (Sonnet 5.5; Codex last run) | 6.53 (6.53) | 7.73 (7.73) | 7.50 (7.67) |
| **Average of A, B and C (the tracked figure)** | **6.48** (6.41) | **7.50** (7.53) | **7.16** (7.28) |
| D: no lens, equal weights (DeepSeek) | 6.36 (5.93) | 7.86 (8.00) | 7.29 (7.79) |
| All four judges | 6.45 (6.29) | 7.59 (7.65) | 7.19 (7.41) |

The same three cells moved on every anchored card, and the weights decided the result. Judge A gained 0.28
because it weighs commands and the browser at 22 of 100. Judge B lost 0.08 because it weighs engineering at 20.
On Judge C's card the two cancel exactly. Without the engineering point the tracked figure would be 6.60.

**Four reviews side by side**

| | 2026-10-02 | 2026-11-13 | 2026-12-01 | 2026-12-08 |
|---|---|---|---|---|
| Tenant | 5.66 | 6.18 | 6.41 | 6.48 |
| OpenClaw | 7.50 | 7.53 | 7.53 | 7.50 |
| Hermes | 7.14 | 7.24 | 7.28 | 7.16 |
| Tenant's distance to OpenClaw | 1.84 | 1.35 | 1.12 | 1.02 |
| Tenant's distance to Hermes | 1.48 | 1.06 | 0.87 | 0.68 |

Tenant's score on each capability across the four reviews:

| # | Capability | 2026-10-02 | 2026-11-13 | 2026-12-01 | 2026-12-08 | Best rival now |
|---|---|---|---|---|---|---|
| 1 | Messaging channels | 3.7 | 3.7 | 3.7 | 3.7 | 10 |
| 2 | Running commands | 4.3 | 6.3 | 6.3 | 7.3 | 9 |
| 3 | Browser & computer control | 3.3 | 4.7 | 4.7 | 6.3 | 9 |
| 4 | Memory & personalization | 7.7 | 7.7 | 7.7 | 7.7 | 8 |
| 5 | Extensibility | 5.7 | 5.7 | 5.7 | 5.7 | 8.7 |
| 6 | Autonomy & scheduling | 6 | 6 | 6 | 6 | 9 |
| 7 | Multi-agent / delegation | 5.7 | 5.7 | 7.3 | 7.3 | 8.3 |
| 8 | Model choice & local LLMs | 7 | 8 | 8 | 8 | 9 |
| 9 | Security & safe defaults | 6.3 | 6.7 | 6.7 | 6.7 | 4 (Tenant leads) |
| 10 | Monitoring & operations | 8 | 8.7 | 8.7 | 8.7 | 8 (Tenant leads) |
| 11 | Install & cross-platform | 4.3 | 4 | 6.3 | 6.3 | 8.3 |
| 12 | Engineering quality & reliability | 7.3 | 7.3 | 7.3 | 6.3 | 4.7 (Tenant leads) |
| 13 | Docs, community & ecosystem | 2 | 3.3 | 4.3 | 4.3 | 9 |
| 14 | Self-improvement loop | 5 | 5 | 5 | 5 | 7.7 |

Channels, memory, extensibility, autonomy and the learning loop have the same score in all four reviews.

## What changed since 2026-12-01

**Tenant** (121 commits, 11 merged pull requests, 6 tags in 7 days)

- **Computer use.** A new `desktop` plugin gives the model eight screen tools: look, zoom, click, drag, scroll,
  type, key, and bring a program to the front. It works on macOS and Windows and, through `fleet_call`, on fleet
  machines. It is not built for Linux. It is off until the operator turns it on. Once on, every look and action
  is in a new approval category, `computer`, which asks, and the card names the program and window. Turns from
  Discord, iMessage and cron are refused, and so are keys typed into a terminal or code editor.
- **Running commands.** `os_python` is a Python runner that keeps its variables between calls. Background
  commands now end as a whole tree and end when Tenant ends. They also run inside the container sandbox, each in
  a container that stops when Tenant's heartbeat stops. There is still no PTY.
- **Security.** The fleet secret-path gap from the last review is fixed (TEN-599). A Windows fleet machine's
  `ProgramData` folder is now sealed at install, after the new standard-user check script found that another
  account could plant a config for the SYSTEM service. Tenant no longer runs cosign: a release is taken only if
  the project's own signature verifies. Hardening scripts for a fresh Linux or Windows host were added.
- **Operations.** A dashboard Overview page (what needs you, tokens, estimated cost, tasks over 1, 7 or 30
  days). Updates and fleet refusals are logged. A Windows service restarts after a failed start and says why.
- **Docs.** The site now keeps Latest (the newest release) apart from Pre-release (`main`), and has a hardening
  page.
- **No change:** channels, the browser tools, skills and MCP, cron, sub-agents, peers, model presets and the
  learning loop. The learning-loop code is byte-identical for the fourth review running.
- **Proof on real machines.** Pull requests and the changelog record four computer-use trials on Windows 11
  with a real model, a hand check on macOS, a Windows 11 end-to-end session in the container sandbox that found
  six defects (all fixed), and live container tests on Docker Desktop. Not shown on a real machine: computer use
  on a fleet machine, the path from a root fleet service into the user's screen session, and the macOS path for
  ending a background job.
- **Tests.** CI is green on this commit on three OSes, with `-race` on Linux. The organiser's Windows run, from
  Git Bash in a shell that was not elevated: 4,526 top-level tests pass, 103 skip, 2 fail (4,389 / 89 / 2 last
  time). Both failures are in "Found along the way".
- **Against it.** None of the 11 pull requests had a reviewer, and five more commits went straight to `main`,
  one of them the `ProgramData` security fix. `main` CI was red on 2 of 13 runs, and one alpha was tagged from a
  red commit. The container sandbox does not work on a Docker Engine installed directly on Linux, in this commit
  or any release before it; the fix (pull request #118) was still open. Every new feature first appeared in an
  alpha between three days and a few hours before the review.

**OpenClaw**

- No security default changed, for the fourth review: the sandbox is still off, and commands still run on the
  host with no prompt.
- Three other defaults moved in v2026.12.1. The Proactive check is opt-in on fresh installs (tighter). Agent
  Templates are on by default. A revoked permission now stops only new runs, not one already going (looser; read
  from the changelog, not the code).
- The rebuilt updater is in stable: side-by-side installs, atomic swaps, rollback when a start fails. All five
  December stable releases still fix blocked, stuck or failed updates or starts.
- No new advisory; the total is still 723. Many permission fixes shipped without one.
- A defect that hides users' own memory files (#205456) is in every December stable. Its fix is only in a beta.
- The backlog is still growing, more slowly: open issues 5,485 to 5,806, open pull requests 4,112 to 4,254.
- Breadth is flat: 33 channels, 186 plugin manifests, 76 model providers. Code Mode and Tool Search lost their
  "experimental" label.

**Hermes**

- **1.0 is a real release, not a new label on 0.23.** 7,261 commits separate it from `v0.23.5`.
- No security default changed, and `SECURITY.md` is byte-identical: commands run on the host, approvals are
  judged by a model, plugins load in-process, and skills the agent writes are not scanned.
- Tighter: an unattended turn can no longer merge, release or push to the main branch, and `/yolo` is for admins
  only. Looser: new installs start at login, a mobile connector and the Google plugin are installed by default,
  and the step limit on sub-agents is gone.
- New: a `device` backend that lets a remote or cloud agent run commands on the desktop's own computer (off by
  default), an Inbox for job results, channels that connect without a restart, and cloud machines that appear on
  sign-in.
- Left the core: bundled chat adapters fall from 26 to 21, both bundled memory plugins are gone, the Google
  provider became a plugin, and the in-tree catalog of 66 MCP definitions was deleted.
- The browser build that lacked a fix for an exploited flaw was replaced in `v0.23.6`.
- Release quality: `v0.23.6` shipped a gateway crash loop for some homes. `v1.0.0` was published after its
  release-candidate run failed, with two tests waived by a maintainer. All 12 canary runs since 2026-12-01
  failed. Five security fixes reached `main` hours after the tag and are not in 1.0. An open P1 issue says the
  core browser tool runs local Python with no approval (#157913), and it ships in 1.0.
- Open bugs rose from 11,787 to 12,106, and CVEs from 46 to 48. CI on `main` passed 29 of its last 30 decided
  runs.

## Where Tenant wins

**Rows where it leads**

- **Security and safe defaults (6.7 against 3.7 and 4).** All four judges put Tenant first. Neither rival moved a
  security default in four reviews.
- **Monitoring and operations (8.7 against 8 and 7.3).** Judges B, C and D put Tenant first. Judge A has it level
  with OpenClaw.
- **Engineering quality (6.3 against 4.7 and 4.7).** Tenant lost a point and still leads, because both rivals
  lost ground too. Judge D has it level with OpenClaw. Judge C warns that a newcomer should not read this lead
  as maturity.
- **Under the security and reliability lens, Tenant is first overall** (6.41 against 6.37 and 6.10). The judge
  calls 0.04 level.
- **Judge D puts Tenant first on multi-agent** (8 against 7 and 7), because of Fleet.

**Wins over the rest**

Things Tenant does that neither rival does, or does clearly better than both. "Named by" is which judges listed
it. All are in the commit that was scored.

| # | Win | Evidence | Comes from | Named by | Likely to last |
|---|---|---|---|---|---|
| 1 | Every sensitive action asks first, on every surface, now including the screen | Every approval category defaults to ask; iMessage to deny; Discord exec and exec-capable cron are off | Default | A, B, C, D | Long. Neither rival has moved these defaults in four reviews |
| 2 | One agent working across machines, with limits each machine keeps | Fleet: a ceiling the master cannot lift, an audit log written on the machine before each call, updates pushed in rollouts with rollback, and now each machine's screen through `fleet_call` | Default once a fleet is set up. The screen is an option and has not run on a real second machine | A, B, C, D | 1 to 12 months, depending on the judge |
| 3 | Computer use that asks for every action and names its target | Its own category that no preset lowers; refused from Discord, iMessage, cron and API-key turns; keys never typed into a terminal or code editor | Option, off until switched on. Three days old | A, B, C, D | 1 to 6 months. Hermes has an open request for the same (#156670) |
| 4 | Background jobs in a container that cannot outlive the agent | Each job's first process is a supervisor fed by a heartbeat; a killed Tenant takes its containers with it in under half a second | Option. Did not work on a Linux Docker Engine in the commit that was scored | A, B, C, D | Months |
| 5 | An updater that takes only a release signed with a key built into the binary, and is proven at every release | Verify, try, back up, swap, confirm, roll back; run on three OSes by the release job, green on all six releases this week | Default in a keyed build | A, B, C, D | Short to medium. OpenClaw's rebuilt updater has rollback but no signature check the judges found |
| 6 | A record of what the agent did that shows tampering | Hash-chained Security log and `tenant security audit`, a second chained log on each fleet machine, and now the text of each screen approval | Default | B, C, D | A year or more |
| 7 | Process memory protected from other programs of the same user | On for every command, no switch. The macOS part has not run on a Mac | Default | A, B, D | Until a rival copies it |
| 8 | Post-quantum pinned links between machines | ML-KEM-1024 and ML-DSA-87 for fleet and peers | Default for those links | A, B, C | Long, but it matters least today |
| 9 | Sensitive data tracked across tools | Text from another machine or from the screen comes back labelled; quoting it outward asks first | Default | A, B | Long |
| 10 | A small supply chain | One static binary, no third-party code loaded in process | By design | B | As long as the design holds. It costs Tenant on extensibility |

Four cautions on this list:

- **Asking for every screen action is not unique in kind.** The Tenant report said neither rival does it, and
  the cards of judges B, C and D repeat that. Judge A found that Hermes also sends every `computer_use` action
  through its approval gate. The difference is that Hermes's default gate lets a model approve.
- **The proof is thin and young.** Every new feature first appeared in an alpha between three days and a few
  hours before the review. Computer use on a fleet machine, a denied screen action, and the path from a root
  fleet service into the user's session have not run on a real machine (TEN-625). There is still no record of a
  fleet acceptance round (TEN-598). Judges A, B and C each name a computer-use score among those they are least
  sure of.
- **Wins 4 and 5 have a hole each.** The container did not work on a Linux Docker Engine in the commit that was
  scored (TEN-618; the fix merged afterwards). The first update from `v0.3.0` is checked by checksum only,
  because `v0.3.0` carries no key (TEN-600).
- **The lower token cost claimed on 2026-10-02 is still unmeasured** (TEN-604), and this run found that a turn
  on a vLLM server records no token counts at all (TEN-626).

**What each rival has that the other two do not**

- **OpenClaw:** native phone and watch apps that act as device nodes; 33 channels with phone calls and meetings;
  an extended-stable release line with security fixes; PostgreSQL as a supported store; event triggers from
  webhooks, mail and MCP servers; Agent Templates on by default; headless nodes that update themselves when idle.
- **Hermes:** browser sign-in through a password manager without the model seeing the password; prices and spend
  limits on paid MCP tools; a plugin catalog of about 2,970 entries pinned to commit hashes with data-flow notes;
  a managed local model runtime; a guard that stops unattended turns from merging, releasing or pushing to the
  main branch (new in 1.0); Microsoft Store and Termux installs; a one-question first run that needs no key.

## Gaps

Every row where Tenant is behind, largest first. Scores are the average of judges A, B and C.

| Gap | 2026-11-13 | 2026-12-01 | Now | What is missing | Smallest change worth a point | Tracked as | Status in Jira (2026-12-08) |
|---|---|---|---|---|---|---|---|
| Channels | 3.7 vs 10 | 3.7 vs 10 | 3.7 vs 10 | Telegram, Slack, WhatsApp, Signal, email, voice, mobile | Telegram or Slack with the approval buttons Discord has | TEN-494 | To do. Four tickets (TEN-525 to TEN-528), none started |
| Docs, community, ecosystem | 3.3 vs 9 | 4.3 vs 9 | 4.3 vs 9 | Users, issues, outside review; no contributing guide or templates; a stale README | A contributing guide and templates, then one outside issue answered or one outside review | TEN-576, TEN-442 | To do. TEN-585 to TEN-587 and TEN-448 not started. TEN-449 still says "to do" though the repo is public |
| Extensibility | 5.7 vs 8.7 | 5.7 vs 8.7 | 5.7 vs 8.7 | Bundled skill scripts do not run; no way to install community skills | Run skill scripts through the existing approval and sandbox path | TEN-496 | To do. TEN-590 and TEN-591 not started |
| Autonomy & scheduling | 6 vs 9 | 6 vs 9 | 6 vs 9 | Webhook, mail and file triggers; delivery beyond Discord; a watchdog on every OS | One authenticated webhook trigger for cron jobs | TEN-497 | To do. TEN-593 and TEN-594 not started |
| Browser & computer control | 4.7 vs 9 | 4.7 vs 9 | 6.3 vs 9 | Linux; clicks at coordinates and full-page views in the browser tool; human takeover; proof on a fleet machine | Coordinate clicks in the browser tool (TEN-579) plus one recorded round on real machines (TEN-625) | TEN-574 | Desktop control (TEN-580) is in progress, with Windows and macOS merged. TEN-579, TEN-581 and Linux (TEN-609) are to do. New: TEN-622, TEN-623, TEN-625 |
| Self-improvement loop | 5 vs 7.7 | 5 vs 7.7 | 5 vs 7.7 | A loop that changes skills by itself with undo; outcome scoring | Ship the missing fitness baseline so the existing gated loop can run | TEN-496 | To do. TEN-592 and the baseline (TEN-452) not started |
| Install & cross-platform | 4 vs 8.3 | 6.3 vs 8.3 | 6.3 vs 8.3 | Homebrew, a Docker image, packages, macOS notarisation, a system-wide Linux service | A Homebrew tap and a Docker image from the release job | TEN-495 | In progress. 9 done, 3 in progress, 6 to do (TEN-539, TEN-567, TEN-596, TEN-597, TEN-616, TEN-617) |
| Running commands | 6.3 vs 9 | 6.3 vs 9 | 7.3 vs 9 | A PTY and multi-line input; a container that works on a Linux Docker Engine | A PTY mode (TEN-582); the Linux container fix (merged after scoring) with the live container tests run in CI on Linux | TEN-575 | The code runner (TEN-584) is done. Background jobs in the sandbox (TEN-583) are merged but the ticket still says "to do". The PTY is to do. TEN-618 still says "in progress" though its fix merged |
| Model choice & local LLMs | 8 vs 9 | 8 vs 9 | 8 vs 9 | Presets for Gemini, OpenRouter, Bedrock, Vertex, Azure | Presets for OpenRouter and Gemini | TEN-577 | To do. TEN-588 not started |
| Multi-agent / delegation | 5.7 vs 8 | 7.3 vs 8.3 | 7.3 vs 8.3 | A workspace per sub-agent; a default spend limit; a recorded fleet acceptance run | A git worktree per sub-agent, or a written record of one fleet round | TEN-530, TEN-497 | TEN-552 and TEN-572 in progress. TEN-598, TEN-595 and TEN-603 to do |
| Memory & personalization | 7.7 vs 8.3 | 7.7 vs 8.3 | 7.7 vs 8 | A vector index; an embedder that needs no separate service | Bundle a local embedder | TEN-577 | To do. TEN-589 not started. Judges B, C and D now have Tenant level with OpenClaw |

The Docker sandbox (TEN-453): 4 tickets done, 12 in progress, 10 to do. On 2026-12-01 it was 4, 11 and 9.

Every gap had an open ticket before this review, so no gap ticket was created. Eight tickets were created for
what the checks found along the way (TEN-619 to TEN-626, below).

**What the judges named as the highest-leverage next steps**

| Judge | First | Second | Third |
|---|---|---|---|
| A: power user | Channels | Skill scripts that run, and a webhook trigger (tied) | A PTY |
| B: security & reliability | Skill scripts through the approval and sandbox path | A webhook trigger and a watchdog | The container on a Linux Docker Engine, proven in CI, then a PTY |
| C: newcomer's guide | Channels | Docs and community | Package installs and notarisation |
| D: no lens | Docs and community: templates, and cut the release | A third chat channel | A Docker image |

1. **Channels** (judges A, C and D). Top of the list for the fourth review running, with no work started.
2. **Skills that run** (judges A and B), and **a webhook trigger** (judges A and B). Each is small next to what
   shipped this week and each is worth a point.
3. **Outside users** (judges C and D). Judge B asks for one outside security review.
4. **A PTY** (judges A, B and C), after the Linux container fix.

Judge B adds a note beyond the gaps. Security and engineering hold 45 of its 100 points, and engineering just
cost 20. The way back has nothing to do with features: let this release sit, tag less often, put every change
through a pull request with a second reader on anything that touches approvals, the updater, the fleet or the
screen, and write down one acceptance round on real machines per release. One more point on security is worth
25: get the container working on Linux, then choose it by default for cron and fleet machines (TEN-602).

## Where the judges split

No score was more than 2 apart, so nothing went to the referee. Five were exactly 2 apart:

| Score | A | B | C | D | Why they differ |
|---|---|---|---|---|---|
| Memory: OpenClaw | 9 | 7 | 8 | 7 | B took a point for the defect that hides users' memory files through five stable releases. A and C held |
| Multi-agent: Hermes | 8 | 8 | 9 | 7 | C credits sub-agents that survive a restart. D marks down the lack of control across machines |
| Security: Tenant | 7 | 6 | 7 | 8 | D weighs "every category asks" over "commands run on the host with nothing confining them", and says 7 is the honest number if isolation matters more than consent. B weighs it the other way and held its 6 |
| Install: Tenant | 6 | 6 | 7 | 5 | D charges the missing packages and Docker image and the fact that computer use is on two OSes only. C credits the install scripts |
| Engineering: OpenClaw | 4 | 5 | 5 | 6 | A kept its word from last time ("another run like this and it should be 4"). D credits a CI that is green on 58 of 62 runs |

**How the four models differed**

- **Opus (A)** moved four scores and gave Tenant its largest gain (+0.28). It is the most generous on computer
  control (5 to 7). It also found that Hermes gates each computer-use action, and corrected its own earlier
  statement about OpenClaw's nodes.
- **Fable (B)** moved five scores and is the only judge whose Tenant total fell (−0.08). It still has Tenant
  first. It made the most checks (21) and found four of the items below by reading the code.
- **Sonnet (C)**, new on this lens, moved four scores and left Tenant's total where Codex had it (6.53). It found
  nothing to correct in the Codex card. It is the kindest to Tenant on running commands (8), Fleet (8), install
  (7) and docs (5), and it raised the cost charge on Hermes.
- **DeepSeek (D)** could open the code for the first time and made 22 checks. Tenant went from 83 to 89 of 140:
  up on seven rows, down on install, engineering and docs. The three rows where it sat 2 below the others last
  time are now within 1, which is what the fuller reports were meant to fix. It marked both rivals down again
  (112 to 110, and 109 to 102).
- **All four agree** on autonomy (6, 9, 8), on Tenant's learning loop (5), and that Tenant's engineering score
  fell by one.

## Found along the way

These are not scores, but they came out of the checks and need attention. New tickets sit under TEN-619.

- **The container sandbox does not work on a Docker Engine installed directly on Linux**, in this commit or any
  release before it. A command runs as uid 65532 and cannot write its own work folder. Linux has no other
  confining backend. TEN-618. Its fix, pull request #118, merged at 20:52 UTC, after the judges scored. The live
  container tests still do not run in CI on Linux, which is part of TEN-602.
- **A fleet update on Windows rolls back when `tenant.exe` is busy for an instant.** Seen once in the organiser's
  full test run and not when the test ran alone. TEN-620 (new).
- **A Windows fleet machine whose folder was tampered with before the `ProgramData` fix is still used after the
  update.** A failed seal at start is only a warning in the machine's own log
  (`cmd/tenant/childctl.go:727-731`). Found by Judge B by reading the code. TEN-621 (new).
- **The screen tools' rule against typing into a terminal is a list of program names.** The Run dialog, an
  Explorer address bar, Task Scheduler and a browser's developer console are not on it, and `super+r` is not
  blocked. With `computer` set to allow, that is a way to run a command outside the exec rules. From Judge B.
  TEN-622 (new).
- **A master can switch on a fleet machine's computer use over the link**, and a `no-exec` machine still serves
  the two tools that take pictures of the screen. Filed as a decision. TEN-623 (new).
- **`TestChildInstallSystemWindows` fails unless an administrator starts the tests.** It fakes elevation but the
  folder seal it applies is real. CI's Windows runner is an administrator. TEN-624 (new).
- **Runs on real machines are still owed** for a denied screen action, computer use on a fleet machine, the root
  service's path into the user's session, the macOS exit path of a background job and macOS process protection.
  TEN-625 (new).
- **A turn on a vLLM server records no token counts.** Judge D's turn (13 model steps, 757 seconds) left 0 and 0
  in `runs.db` and nothing in `usage.db`. The streamed request does not ask the server for usage. The Overview's
  tokens and cost read zero for a local model. TEN-626 (new).
- **The first update from `v0.3.0` is checked by checksum only.** Every later update is signature-checked. The
  Tenant report also said the release job no longer installs cosign. It still does, and releases still carry a
  cosign bundle; only Tenant's own use of cosign is gone. TEN-600.
- **Process.** None of 11 pull requests had a reviewer, five commits went straight to `main` (one a security
  fix), one alpha was tagged from a red commit, and there were 6 tags in 7 days. TEN-587.
- **Stale text.** The README says "Eight categories" (there are nine) and names only Seatbelt
  (`README.md:140-145`). 22 code comments cite `docs/plans/gap6-fleet-plan.md` and 2 files cite
  `docs/plans/exec-depth-plan.md`; neither is in the repo. Two messages still call the container backend
  "planned". `docs/fleet-runbook.md:35` still says "Not yet tried on a real" master. TEN-606.
- **`os_python` drops its variables after 30 minutes unused** (`internal/plugins/osys/pyrun.go:34`). The
  changelog does not say so. No ticket; it is one sentence for the docs.
- **Carried over, unchanged:** what a new fleet machine inherits (TEN-601, now with `computer` excepted), cron
  not confined by default (TEN-602), no default spending limit for team runs (TEN-603), the fixed token cost not
  measured for the fourth review (TEN-604), read-only git running what a folder's config names (TEN-607). Of the
  two shell-dependent tests one is fixed and `TestBashCompletionParses` is not (TEN-605).
- **Jira statuses that do not match the code.** TEN-583 and its parent TEN-575 say "to do" though the work is
  merged. TEN-574 says "to do" though TEN-580 is half delivered. TEN-449 says "to do" though the repo is public.
  They were left as they are for the owner to move.
- No file in any of the three repositories tried to direct the review.

**Corrections to the 2026-12-01 record** (the old files are left as they were)

- OpenClaw's node upgrades are not "done by hand". Headless nodes update themselves when idle, and did before
  2026-12-01. What is true: the gateway does not push updates to nodes, and commands on a node cannot run in the
  background.
- The 2026-12-01 Hermes report placed the `approvers_only` setting in `v0.23.5`. It is new in 1.0.
- Hermes `v0.23.6` came out hours after the 2026-12-01 figures were taken, so stable users ran it, not
  `v0.23.5`, for six of the seven days.
- The 2026-12-01 count of 97 OpenClaw provider ids was taken on `main`. At the stable tag it is 96.

## Next review

Re-run the same method against the same 14 capabilities and the same rubric file. Keep A, B and C anchored to
their cards from this run and Judge D unanchored. Things to settle or fix:

- **Lens C's model.** Either sign Codex in again and anchor it to this card, or keep Sonnet. Say which in the
  summary.
- **Score what users can install.** This run scored `main` as the release at the owner's request. Next time say
  again which it is. The release will not be the commit that was scored: `main` moved to `ab46e4a` an hour
  after the cards were written.
- **Judge D inside Tenant.** Count its tokens from the server, since Tenant records none for vLLM (TEN-626), and
  give it a larger tool-result limit so it can read long files whole.
- **Write the whole audit before the judges start**, so no judge scores without part of it.

Add a new dated folder next to this one and a row to [the index](../README.md).
