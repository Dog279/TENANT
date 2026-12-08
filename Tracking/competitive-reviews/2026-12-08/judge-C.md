# Judge C: newcomer's guide lens (2026-12-08)

## Organiser's note

**Who this judge is.** Claude Sonnet 5.5 (`claude-sonnet-5-5`), run as a subagent. On 2026-12-01 this lens was scored by OpenAI `gpt-5.6-sol` through the Codex CLI. On this run the Codex CLI could not sign in (`invalid_refresh_token`, also on a retry), and the owner chose to run the lens on another model. So this lens changed model between the two runs. The card starts every cell from the Codex card's score and uses its weights and its cost-of-ownership step.

**Method.** One subagent run in the review worktree at `06786d0`, with the rubric, the 2026-12-01 Judge C card as its anchor, the audit note and the three evidence reports. It made 16 read-only checks against Tenant's code, the two rival clones and GitHub (its opening paragraph says 15; the list has 16), in 17 tool calls and about 191,000 tokens. Unlike Codex on 2026-12-01 it had the network, so it checked the install endpoints itself. It changed no file but this one.

**Arithmetic.** Re-added by the organiser: the weighted sums 663, 793 and 770 are right. Note one change of method inside this card: it takes 0.20 off Hermes in the cost-of-ownership step, where the 2026-12-01 card took 0.15. With 0.15, Hermes would be 7.55 on this card and 7.18 in the tracked average, not 7.50 and 7.16.

The text from here down is the model's card, unedited.

## Who I am and what I could check

I am Claude Sonnet 5.5 (`claude-sonnet-5-5`). The 2026-12-01 card I am anchored to was written by a different model, OpenAI `gpt-5.6-sol` run through the Codex CLI, because that tool could not be used today. I treat its score in every cell as my starting point, as if it were my own, and I use its weights and its cost-of-ownership step. Where I change either, the card says so.

Lens: a technically able newcomer choosing one self-hosted agent to run today. Extra weight on usability, cost of ownership, upkeep and maturity. Tenant is scored as `main` at `06786d0`, the release being cut today (rubric, "How rule 1 applies to Tenant on this run"). OpenClaw is scored at `v2026.12.5` and Hermes at `v1.0.0`.

What I could check: I read the rubric, the 2026-12-01 card, the audit note and the three reports in full, and ran 15 read-only checks (git show/grep on the Tenant worktree and both clones, `curl -sI`, `gh release list`, `gh pr view`). I ran nothing from any repo, and changed no file except this card. I did not open any other 2026-12-08 judge card or a 2026-12-08 README.

What I could not check: anything that needs running a product (prompt size, real token spend, whether an updater works), Hermes's `.exe`/`.dmg` channel at 1.0, the real-machine runs Tenant's PR bodies describe, and OpenClaw's revocation change (changelog only).

## Spot checks

1. **Tenant: what a newcomer installs right now.** `git describe` gives `v0.4.2-alpha.1-1-g06786d0`, and `curl -sI github.com/Dog279/TENANT/releases/latest` redirects to `/releases/tag/v0.3.0`. `gh release list` shows six pre-releases after it. So until the owner cuts the release, the one-liners install `v0.3.0`, not what I am scoring. The rubric tells me to score `main` as the release, so I do, but this is the biggest single caveat for a newcomer reading this card today. **The report held up.**
2. **Tenant installer verifies checksums.** `scripts/install.sh:109-120` downloads `checksums.txt`, hashes the archive with `sha256sum` or `shasum`, and dies if the archive is not listed. **The report held up.**
3. **Tenant background token cost with nobody asking.** `cmd/tenant/commands.go:1766-1772`: `--self-improve` defaults true, distillation every 10 minutes, profile re-synthesis every 15 minutes (the code comment calls it an LLM call), nightly eval `0` (off). **The report held up.**
4. **Tenant computer use is off by default.** `internal/config/config.go:76-83` says `Desktop` is "Off unless true", an operator switch that sits above the approvals, and each action then goes to the `computer` category, which asks. **The report held up.**
5. **Tenant `os_python` exists and asks wherever exec asks.** `internal/plugins/osys/dispatch.go:166` registers it `Gated: true` with the text "running code is running a command, so it needs exec permission or approval". `go.mod` has no `pty` match. **The report held up.**
6. **Tenant container sandbox on native Linux Docker.** `gh pr view 118` shows it OPEN, titled "a container command can write its work folder on a Linux engine". It is not in what I score, so Linux has no working confinement backend in this release. **The report held up.**
7. **OpenClaw host-exec default at the stable tag.** `git show v2026.12.5:src/infra/exec-approvals-config.ts` still has `DEFAULT_SECURITY = "full"` and `DEFAULT_ASK = "off"`. **The report held up.**
8. **OpenClaw sandbox default.** `src/agents/sandbox/config.ts` at the tag: `mode: ... ?? "off"`. **The report held up.**
9. **OpenClaw background spend.** `src/memory-host-sdk/dreaming.ts` at the tag: `enabled: parseBoolean(dreaming?.enabled) ?? true`. **The report held up.**
10. **OpenClaw Proactive check.** `docs/gateway/heartbeat.md` at the tag: "Fresh setup creates one Proactive check job ... and leaves it disabled". This is the one real cost default that moved in a newcomer's favour. **The report held up.**
11. **OpenClaw update failures in the latest stable.** `CHANGELOG/2026.12.5.md:30` is headed "Gateway updates and restarts" and lists updates that now accept single-file settings and continue when the audit archive is full. The report's two quoted phrases ("updates being blocked ...", "staying offline after a configuration restart") do not appear word for word in the file; the substance (an update/start fix in every December stable) holds. **The report held up on substance; its quotes are loose.**
12. **Hermes defaults at `v1.0.0`.** `config_defaults.py` has `"backend": "local"` (line 286), approvals `"mode": "smart"` (1620-1621), `"isolation": "in_process"` (1677), `"guard_agent_created": False` (1420) and `"max_iterations": None` for subagents (1308). **The report held up.**
13. **Hermes starts at login by default for new installs.** `apps/bootstrap-installer/src/store.ts:81-82`: `$installGatewayService = atom<boolean>(true)`, commented "checked by default". **The report held up.**
14. **Hermes default-installed plugin.** `plugin-catalog/hermes-mobile-app-connector.yaml` has `default: true`, in-process, "two background threads", with a disclosure paragraph. **The report held up.**
15. **Hermes adapters and per-review cost.** `git ls-tree v1.0.0 plugins/platforms/` lists 21 entries, matching the report (26 at `v0.23.5`). `agent/turn_finalizer.py:634-637` still says the background review "costs ~30K tokens / event". **The report held up.**
16. **Install endpoints.** `curl -sI` returns 200 for `openclaw.ai/install.sh` and `hermes-agent.nousresearch.com/install.sh`. **The report held up.**

## Scores (1–10)

| # | Dimension | Tenant | OpenClaw | Hermes | Justification (decisive evidence) |
|---|---|---:|---:|---:|---|
| 1 | Messaging channels and surfaces | 4 | 10 | 9 | Tenant: Discord, iMessage, TUI, dashboard only; channel code byte-identical to last week (report section 1); the new Overview page does not add a place to chat from. OpenClaw: 33 channels plus native apps, in stable. Hermes: adapters went from 26 to 21 in stable (spot check 15), still Telegram, Slack, WhatsApp, Signal, email, Matrix, plus a 117-entry platform catalog, voice and mobile apps; held at 9. |
| 2 | Tool execution | 8 | 9 | 9 | Tenant: `os_python` (a runner that keeps state), background commands that end whole and end with Tenant, and background jobs inside the container sandbox. Proof: live Docker runs and a Windows 11 end-to-end session with a real model (PRs #113, #114, #116). Still no PTY, the container path is opt-in, and the container is broken on native Linux Docker (PR #118 open). OpenClaw and Hermes: PTY, code kernel, mature process control, unchanged. |
| 3 | Browser and computer use | 6 | 9 | 9 | Tenant: new `desktop` plugin, eight tools with coordinate clicks on screenshots, macOS and Windows, off until the operator turns it on, then every action asks. Proof: four Windows 11 trials with a self-hosted model and a macOS hand check; the fleet and root-child paths were not run. Browser is still locator-only, no takeover, no Linux. OpenClaw: browser handoff plus a `computer` tool. Hermes: Bot Screen takeover and password-manager sign-in; browser tool bugs are charged under row 9. |
| 4 | Memory and personalization | 8 | 8 | 6 | Tenant: tiered hybrid memory, encrypted per-machine fleet memory, a token-count cache; still needs a separate embedder and has no vector index. OpenClaw: strong design, but #205456 (memory files silently excluded after upgrade) is open in every December stable; held at 8, see "least sure". Hermes: 2,200 and 1,375 character built-in memory; the two bundled memory plugins moved to Labs. |
| 5 | Extensibility (skills, plugins, MCP) | 6 | 9 | 9 | Tenant: no hub, skill scripts still listed and not run, skills and MCP code byte-identical; only 1Password `desktop_setup` and the `desktop` plugin are new. OpenClaw: ClawHub, Templates now on by default. Hermes: about 2,970 SHA-pinned catalog entries; the 66-entry in-tree MCP catalog was deleted without an upgrade-note line, which is a small cost to a newcomer, not enough to move 9. |
| 6 | Autonomy and scheduling | 6 | 9 | 8 | Tenant: cron engine byte-identical; the only gain is a Windows service that restarts after a failed start. No webhook, mail or file trigger. OpenClaw: webhooks, mail, MCP events, conditions. Hermes: cron with catch-up, Inbox, `/loop`, and a new guard that refuses merges and pushes to `main` from unattended turns. |
| 7 | Multi-agent and delegation | 8 | 8 | 9 | Tenant: fleet unchanged in design, more logging and revoke fixes, computer use reachable on fleet machines; there is still no acceptance record (TEN-598) and `docs/fleet-runbook.md:35` still says the LAN port was "Not yet tried on a real" master. Hermes: durable subagents, worktree view, Cloud machines; its subagent step cap was removed by default. OpenClaw: no fleet plane. |
| 8 | Model flexibility and local LLMs | 8 | 9 | 9 | Tenant presets byte-identical; two small fixes. OpenClaw: 76 provider manifests. Hermes: 37 core providers plus Google as a default-installed plugin; Google AI Ultra sign-in refused for non-testers on day one. |
| 9 | Security and safe defaults | 7 | 4 | 4 | Tenant: every category asks on local surfaces; new `computer` category asks and is refused from relays and cron; process protection on. Against it: commands still run on the host by default, there is no working Linux container sandbox, a dashboard sign-in key from another computer can now switch on computer use, a standard-user check found a real Windows hole (ProgramData, fixed), and five commits went to `main` with no PR, one a security fix. Held at 7. OpenClaw: `full`/`off` host exec and sandbox off unchanged (spot checks 7, 8); 12.1 made revocation apply to new runs only; no new advisory. Hermes: same host/`smart`/in-process defaults, SECURITY.md byte-identical, P1 #157913 (`browser_exec` runs Python with no approval gate) still open, five security fixes landed on `main` after the tag. |
| 10 | Observability and operations | 9 | 8 | 8 | Tenant: update events logged with how verified, fleet log additions, an "not scored" alert, service start failures recorded; a release smoke job green on all six releases. Not exercised: the dashboard's new update progress bar ran only against a simulated update. OpenClaw: audit ledger on, but every December stable still fixes an update or start failure. Hermes: two P1 resource bugs closed, updates end applied or rolled back; a first-day Windows update-lock deadlock (#166273). |
| 11 | Install, setup UX and cross-platform | 7 | 9 | 9 | Tenant: per-user scripts that verify SHA-256 (spot check 2), `tenant setup`, an echo backend for a no-key trial, doctor; `tenant setup` now asks who may open the dashboard. No package manager, Docker image or notarisation, and the Linux service is a user unit. The scripts are the same ones that answer today (200), but they resolve to `v0.3.0` until the cut (spot check 1). OpenClaw: installer fixes, native Windows via the Store. Hermes: broadest paths (script, MSIX bundles, macOS, Docker, Nix, Termux), one-question keyless start; the login-start box is ticked by default (spot check 13) and Windows day-one bugs keep it from a 10. |
| 12 | Engineering quality and reliability | 6 | 5 | 5 | Tenant: CI green on three OSes at `06786d0` and release smoke green six times, but 2 of 13 `main` CI runs failed (one commit was tagged `v0.4.1-alpha.2`), 11 PRs had no review, five commits skipped PRs, six tags in seven days, and the new features are one to three days old with only the owner's lab as users. The organiser's local run failed 2 tests (one depends on admin rights, one a timing fault under load). OpenClaw: all five December stables fix update or start failures; backlog still rising at the same daily rate. Hermes: v0.23.6 shipped a start-up crash loop for some homes (#163932) and the fix reached stable only with 1.0; 1.0 was published over a failed release-candidate run with two tests waived; all 12 canary runs failed; 51 bugs in the first 7.5 hours; no release pulled. |
| 13 | Docs, community and ecosystem | 5 | 9 | 9 | Tenant: versioned docs site now has a Pre-release copy (200) and a hardening page; README still says "Eight categories" (nine on `main`) and names only Seatbelt; 0 stars, 0 issues ever, no CONTRIBUTING or templates, no outside user. OpenClaw: 395k stars, about 3,900 contributors, 1,500 doc files. Hermes: 269k stars, 440 pages, first curated 1.0 notes; README and developer docs still use 0.x numbering. |
| 14 | Self-improvement loop | 5 | 8 | 8 | Tenant: `internal/improve`, skills and `baselines/` unchanged for a fourth review; still no fitness baseline or outcome scoring. OpenClaw: automatic learned-skill versioning with undo, review forks now reuse the prompt cache. Hermes: ledgered mutations with rollback, curator, unchanged. |

## Changes from the 2026-12-01 card

| # | Dimension | Product | Was | Now | Why |
|---|---|---|---:|---:|---|
| 2 | Tool execution | Tenant | 7 | 8 | The 2026-12-01 gap table asked for a persistent code runner and background work under confinement. `os_python` and sandboxed background jobs now exist in the release being cut, proven by live Docker and Windows 11 sessions. Held below 9: no PTY, opt-in container, broken on native Linux Docker. |
| 3 | Browser and computer use | Tenant | 5 | 6 | The anchor's gap was coordinate-aware desktop control. The `desktop` plugin supplies it for macOS and Windows, off by default and behind its own asking category, with four real-machine Windows trials. Browser coordinate clicks, takeover and Linux are still missing, so only one point. |
| 12 | Engineering quality and reliability | Tenant | 7 | 6 | Process got worse: 0 of 11 PRs reviewed, five direct pushes (one a security fix), a red commit tagged, six tags in seven days, and a real Windows privilege hole found in the lab. Every new feature is days old with owner-only proof (rule 4). Release smoke and CI on the final commit stay green, so only one point. |
| 12 | Engineering quality and reliability | Hermes | 6 | 5 | The 2026-12-01 score rested on four clean stable patches. This week v0.23.6 shipped a crash loop on affected homes, 1.0 was published over a failed release-candidate run with waived tests, all canaries failed, and 51 bugs came in within 7.5 hours. No release was pulled and CI on `main` is 97% green, so I stop at 5. |

**Corrections to the anchor:** none. I found no cell where the 2026-12-01 score was wrong on the evidence it had.

Cells I looked at hard and held:

- **Tenant #9 (7):** new reach (screen control, a sign-in key that can enable it over the network) and an unreviewed security push offset the new asking category and process protection. The unfixed Linux container problem means Linux still has no confinement backend. Hold.
- **Tenant #11 (7):** nothing in the install path changed in kind. The scripts are good, and the missing package manager and notarisation are the same gap. I did not move it for the owner's cut, because the cut is a decision, not a change in what installs.
- **Tenant #7 (8):** more fixes, still no acceptance record. Hold.
- **OpenClaw #12 (5):** the backlog still grows at the same daily rate (+5.9% in 7 days against +15% in 18). Five of five stables fix updates. Hold.
- **OpenClaw #4 (8):** #205456 is a real newcomer-visible defect, but it hits users upgrading from older versions, and the fix is in the 12.6 beta. Hold.
- **Hermes #9 (4):** two real tightenings (unattended VCS writes, `/yolo` in private chats), offset by an open P1 with no approval gate and defaults that did not move. Hold.
- **Hermes #11 (9):** one-question keyless setup and the widest paths; login-start-by-default and day-one Windows bugs stop at 9.
- **Hermes #1 (9):** 26 to 21 adapters, but the common messengers are all still bundled.

## Overall

Weights, same as 2026-12-01 and summing to 100: Install/setup 12, Engineering reliability and upgrade pain 12, Security defaults 10, Docs/community 10, Channels 8, Tool execution 8, Model flexibility and local LLMs 8, Observability 7, Memory 6, Extensibility 6, Autonomy 5, Browser 4, Multi-agent 2, Self-improvement 2.

Weighted sums, in that order:

- **Tenant:** 7×12 + 6×12 + 7×10 + 5×10 + 4×8 + 8×8 + 8×8 + 9×7 + 8×6 + 6×6 + 6×5 + 6×4 + 8×2 + 5×2 = 84 + 72 + 70 + 50 + 32 + 64 + 64 + 63 + 48 + 36 + 30 + 24 + 16 + 10 = **663**, or **6.63**. (2026-12-01: 663. The two gains, +8 for tool execution and +4 for browser, cancel the 12 lost in engineering.)
- **OpenClaw:** 9×12 + 5×12 + 4×10 + 9×10 + 10×8 + 9×8 + 9×8 + 8×7 + 8×6 + 9×6 + 9×5 + 9×4 + 8×2 + 8×2 = 108 + 60 + 40 + 90 + 80 + 72 + 72 + 56 + 48 + 54 + 45 + 36 + 16 + 16 = **793**, or **7.93**. (Unchanged.)
- **Hermes:** 9×12 + 5×12 + 4×10 + 9×10 + 9×8 + 9×8 + 9×8 + 8×7 + 6×6 + 9×6 + 8×5 + 9×4 + 9×2 + 8×2 = 108 + 60 + 40 + 90 + 72 + 72 + 72 + 56 + 36 + 54 + 40 + 36 + 18 + 16 = **770**, or **7.70**. (2026-12-01: 782.)

The cost-of-ownership step is the same one as on the 2026-12-01 card (a subtraction for what spends tokens or time with nobody asking, and for upkeep). I changed the size of one adjustment.

| Product | Weighted | Cost-of-ownership adjustment | Overall | 2026-12-01 |
|---|---:|---|---:|---:|
| OpenClaw | 7.93 | −0.20 (unchanged): Dreaming on, self-learning `auto`, Active Memory and new idle prompt-cache prewarms spend tokens unasked; all five stables fix update or start failures. The Proactive check is now off on fresh installs, which helps a little and does not change the size. | **7.73** | 7.73 |
| Hermes | 7.70 | −0.20 (was −0.15): background review is still about 30K tokens per event, the prompt-size figure is unmeasured, and subagents now run without a step cap by default; start at login and a default-installed mobile connector add things that run unasked. The idle-CPU P1s being fixed does not offset these. | **7.50** | 7.67 |
| Tenant | 6.63 | −0.10 (unchanged): self-improvement on by default with 10- and 15-minute jobs; no default team-run spend limit; the fixed per-call prompt cost has never been measured. The new Overview page shows tokens and estimated cost per task, which helps an operator see it. | **6.53** | 6.53 |

OpenClaw leads, Hermes is 0.23 behind it (it was 0.06), and Tenant is about a point behind Hermes, as before. For a newcomer today, Tenant's score assumes a release that does not exist yet: the one-liners give `v0.3.0` until the owner cuts it, and that release has none of this week's gains.

## Wins over the rest

**Tenant, ranked by how much each matters to a newcomer:**

1. **Asking by default, on every surface.** Every approval category asks on local surfaces and Discord, iMessage denies, and the new screen category asks too. OpenClaw runs host commands with no prompt (`full`/`off`) and Hermes uses a model-judged `smart` mode. **Default, in the release being cut; likely a 9 to 18 month lead,** because the rivals would have to change settings their users depend on. It is the first thing a cautious newcomer feels.
2. **Control over other machines that cannot be talked out of its limits.** Each child keeps a ceiling the master cannot lift, writes a hash-chained audit record before each call, and updates with verified rollout and rollback. OpenClaw has per-node approvals but a permissive baseline and no master-driven rollout; Hermes has no cross-owner push. **Option after `tenant fleet init`; 6 to 12 months.** Real-machine proof is thin (no acceptance record).
3. **Computer use that asks per action and is off until the operator switches it on.** Refused from relays and cron, names the target window, refuses keys into terminals and editors. Neither rival's report describes a default per-action prompt. Hermes has takeover, which Tenant lacks. **Option, off by default, new in this cut and three days old; 3 to 6 months,** since Hermes's own issue #156670 asks for the same thing.
4. **Operations you can read.** Doctor, hash-chained security log, update events that say how the update was verified, backups, and a release smoke job that installs, updates and removes the service on three OSes every release. **Default; 6 to 12 months.**
5. **Background jobs that die with Tenant, inside a container.** Heartbeat-chain supervisor, tried live on Docker. **Option, needs a container profile, and does not yet work on native Linux Docker (PR #118 open); 3 to 6 months.**
6. **Pinned post-quantum machine transport.** Mutual pinned ML-KEM/ML-DSA between fleet machines and peers. **Default once those services are on; 6 to 12 months.** It matters little to a first-time user.

**OpenClaw:**

- **Reach.** 33 channels, native iOS/Android/watch apps as device nodes, telephony and meeting plugins. **Bundled options, in stable.**
- **An extended-stable channel with backports** (`v2026.10.35`, 2026-12-06). Neither rival offers one. **Option, available today.**
- **PostgreSQL as a supported store; Agent Templates on by default** (shareable bundles of instructions, skills, plugins and schedules). **Option and default respectively, in stable.**
- **Packaged headless nodes that update themselves when idle, with fallback to the previous runtime.** **Default for packaged nodes.**

**Hermes:**

- **Easiest start.** A one-question keyless setup and the broadest install paths (script, signed MSIX, macOS app, Docker, Nix, Termux). **Default, in stable.**
- **A SHA-pinned catalog of about 2,970 plugins** with data-flow disclosures and official/verified/community tiers. **Default behaviour, in stable.**
- **Managed local llama.cpp that defers review work until the GPU is idle.** **Option, in stable.**
- **Spend limits on priced MCP tools; an unattended-turn guard that refuses merges and pushes to the main branch.** **Option once a price is declared; default for the guard, new in 1.0.**

## Gaps

| # | Dimension | Tenant | Leader | Gap | What is missing | Smallest change worth one point |
|---|---|---:|---|---:|---|---|
| 1 | Channels | 4 | OpenClaw 10 | 6 | Telegram, Slack, WhatsApp, Signal, email as a channel; voice; mobile app; delivery to anything but Discord | Ship Telegram in a release, with setup in `tenant setup` |
| 2 | Tool execution | 8 | OpenClaw/Hermes 9 | 1 | PTY and interactive programs; a working container on native Linux | Merge and release PR #118, then add a PTY |
| 3 | Browser and computer use | 6 | OpenClaw/Hermes 9 | 3 | Browser coordinate clicks, full-page capture, human takeover, Linux screen control | Browser takeover (TEN-581) |
| 4 | Memory | 8 | OpenClaw 8 | 0 | A bundled embedder and a vector index | none needed for a point against the leaders |
| 5 | Extensibility | 6 | OpenClaw/Hermes 9 | 3 | Running skill scripts, any skill catalog, community skill install | Execute skill-declared scripts under the existing trust and approval controls (TEN-590) |
| 6 | Autonomy | 6 | OpenClaw 9 | 3 | Webhook, mail, file and event triggers; a general watchdog | One authenticated webhook trigger (TEN-593) |
| 7 | Multi-agent | 8 | Hermes 9 | 1 | A worktree per sub-agent, default spend ceiling, a written fleet acceptance record | Record a multi-machine fleet round with machines, OSes and duration (TEN-598) |
| 8 | Models | 8 | OpenClaw/Hermes 9 | 1 | First-class Gemini, OpenRouter and Bedrock presets | Add tested presets (TEN-588) |
| 11 | Install | 7 | OpenClaw/Hermes 9 | 2 | Package manager, Docker image, notarisation, a system-wide Linux service | Homebrew tap and winget, plus macOS notarisation (TEN-596) |
| 12 | Engineering quality | 6 | Tenant 6 (OpenClaw/Hermes 5) | 0 | Review on PRs, no direct pushes, fewer tags, features proven for more than days, and some outside users | Require one review and stop pushing to `main` directly (TEN-587) |
| 13 | Docs and community | 5 | OpenClaw/Hermes 9 | 4 | Outside users and contributors, CONTRIBUTING, issue templates, an updated README | Add contribution and issue templates, fix the README's category count and sandbox text, and get one outside issue answered |
| 14 | Self-improvement | 5 | OpenClaw/Hermes 8 | 3 | A shipped fitness baseline, outcome scoring, skill rollback tied to evaluation | Ship `baselines/fitness.json` and require an eval gain before a learned skill is kept (TEN-452, TEN-592) |

Row 9 (7) and row 10 (9) are ahead of both rivals, so they are not listed as gaps. Row 12 is ahead of both on my scores but only because the rivals lost points this week; a newcomer should not read it as Tenant being mature.

**The three highest-leverage gaps (gap × weight):**

1. **Channels: 6 × 8 = 48.** A newcomer wants to message the agent from the apps they already use. One mainstream channel in a release would also help the other rows, since it brings users.
2. **Docs and community: 4 × 10 = 40.** The docs are adequate. What is missing is anyone outside the project, and the README is stale on the new category count and the sandbox backends.
3. **Install and distribution: 2 × 12 = 24.** Familiar package paths and a notarised macOS build reduce both the trust and upkeep cost for a newcomer. (Self-improvement, extensibility and autonomy each have a gap of 3 but weigh 2, 6 and 5, and come to 6, 18 and 15.)

## Where I am least sure

1. **Tenant #12 (6).** I moved it down on process and age of features. A reader could say that the green CI on three OSes, six green release smoke runs and open honesty about what was not tested justify holding 7. Against that: no review, five direct pushes, a hole in a SYSTEM service found only by a lab check, and no user but the owner. If the owner gets outside use before the next run, this could go back up.
2. **Hermes #12 (5).** The crash loop affected homes with a leftover QQ Bot folder, not everyone, and no release was pulled. The waived tests were described as harness faults, and the later fix commits fit that. A reader could hold 6. I went to 5 because a newcomer's first stable build in the week was a start-up crash and 1.0 went out over a red release candidate, while the 1.0 bug count is only 7.5 hours old.
3. **Tenant #3 (6) and #2 (8).** Both rest on PR bodies and changelog entries that the owner wrote about the owner's lab; I ran none of it. The computer-use trials were on Windows 11 with one self-hosted model, the macOS path is by hand, and the container path is broken on native Linux. If a different machine shows them failing, each is one point lower.

## Found along the way

- The Tenant one-liners and "Latest" still point at `v0.3.0` at review time (`releases/latest` redirects to `v0.3.0`), so a newcomer today gets none of what this card scores until the cut.
- The Tenant README says "Eight categories" and names only Seatbelt (`README.md:140-145`); `main` has nine categories and a container backend.
- The OpenClaw report's two quoted 12.5 update-fix phrases do not appear word for word in `CHANGELOG/2026.12.5.md`; line 30 of that file does record the update fixes, so the claim stands.
- Hermes's in-tree MCP catalog removal (66 entries) is not in its 1.0 upgrade notes, as the Hermes report says; I did not re-check this one beyond the report.
