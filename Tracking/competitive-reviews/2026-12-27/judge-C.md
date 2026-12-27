# Judge C: newcomer's guide lens (2026-12-27)

## Organiser's note

**Model.** OpenAI `gpt-5.6-sol`, run through the Codex CLI 0.144.3 (`codex exec -m gpt-5.6-sol -s read-only`, reasoning effort `xhigh`). The card says the model's id is not shown to it; the id here is from the runner's own header. On 2026-12-08 this lens ran on Claude Sonnet 5.5 because Codex could not sign in, so this card is anchored to a card another model wrote. The run used 158,420 tokens.

**Isolation.** The judge worked alone. Its card left the shared workspace as soon as it was written, and the organiser read back every one of its 49 commands: each touched only the judge's own private folder, the evidence folder and the code copies. None opened another judge's folder, the organiser's files or an earlier review. Its sandbox was read-only with no network, so it made no GitHub calls; its last message was saved as this card.

**Arithmetic.** Re-added by the organiser: the weighted sums 655, 793 and 770 and the three overall figures after the cost-of-ownership step are right.

**Referee.** The one cell that went to the referee (OpenClaw, security) was ruled 4, which is this card's own score, so nothing on this card changes.

Everything below this note is the judge's card, unedited.

## Who I am and what I could check

I am OpenAI Codex, based on GPT-5. My exact deployed model ID is not exposed in my system prompt.

Lens: a technically able newcomer choosing one self-hosted agent to run today. I give extra weight to usability, cost of ownership, upkeep and maturity.

I am anchored to the 2026-12-08 Judge C card written by Claude Sonnet 5.5 (`claude-sonnet-5-5`). I started every cell from that card. I kept its weights and cost-of-ownership step. Unlike that run, all three products are scored at their stable releases: Tenant `v0.4.2`, OpenClaw `v2026.12.21`, and Hermes `v1.1.1`.

I read the anchor, rubric, audit and three dossiers in full. I made 25 read-only checks against the supplied release trees. I ran no product, test, installer or repository script.

I could not check runtime behaviour, update success on real machines, prompt size, real token bills, issue states, release endpoints or GitHub statistics. Those live claims are marked “not checked by me” when they decide a score.

## Spot checks

1. **Tenant’s stable channel set.** `tenant-v0.4.2/internal/plugins/telegram` does not exist; it exists on `tenant-main`. Telegram is pre-release only. **The report held.**
2. **Tenant’s stable scheduling authority.** `v0.4.2` has a test explicitly recording that `cron_add` changes the schedule from Discord with nobody approving it. **The report held.**
3. **Tenant’s stable Claude Code boundary.** The CLI arguments in `v0.4.2` set prompt and output options but no tool restriction. The Claude CLI can therefore retain its own tools. **The report held.**
4. **Tenant’s Linux container repair.** The `v0.4.2` changelog records native and rootless Docker tests and the writable-folder fix. **The report held.**
5. **Tenant’s strict-model computer-use fault.** Stable marshals an empty `required` slice as `null`; `main` first copies it into a non-nil slice, producing `[]`. **The report held.**
6. **Tenant’s approval default.** Stable declares nine categories, including `computer`, and `ModeAsk` is the zero-value default. **The report held.**
7. **Tenant’s execution default.** Stable explicitly chooses the host for ordinary interactive surfaces. Linux and Windows have no built-in confining backend. **The report held.**
8. **Tenant’s background spend.** Stable enables self-improvement, distillation every 10 minutes and profile synthesis every 15 minutes; the latter is labelled an LLM call. **The report held.**
9. **Tenant’s new improvement loop.** `improvectl.go` exists only on `main`/`rc.5`. Neither tree ships a fitness baseline. A kept RC change goes live when approval is unset. **The report held.**
10. **Tenant’s release-documentation split.** The `main` README advertises Telegram, Gemini, OpenRouter and Seatbelt on by default, while the stable README does not. The live installer serving `v0.4.2` was checked by the organiser, not by me. **The report held.**
11. **OpenClaw’s exec default.** Stable code says `DEFAULT_SECURITY = "full"` and `DEFAULT_ASK = "off"`. **The report held.**
12. **OpenClaw’s sandbox default.** Stable code and docs both say sandboxing is off by default. **The report held.**
13. **OpenClaw’s memory removals.** Stable docs say Dreaming is removed with no replacement and automatic memory quarantine no longer exists. **The report held.**
14. **OpenClaw computer-use approval.** Stable docs say the driver bypasses its own approvals and no action gets a separate prompt. Windows Hub still lacks `computer.act`. **The report held.**
15. **OpenClaw remote execution.** Node execution is synchronous; saved SSH machines support foreground commands only, without PTY or environment overrides. **The report held.**
16. **OpenClaw self-learning.** Skill Workshop defaults to `auto`, while channel notices default off. **The report held.**
17. **OpenClaw background cost.** Idle summaries are on above 150,000 tokens and may cost money while the user is away. Prompt-cache prewarms start above 50,000 tokens. **The report held.**
18. **OpenClaw browser handoff.** The browser panel lets a person sign in or solve a CAPTCHA, and Take control pauses agent input. **The report held.**
19. **OpenClaw PostgreSQL support.** Stable documents PostgreSQL 16–19 for five store families. **The report held.**
20. **Hermes core defaults.** Stable uses local host execution, `smart` approvals, empty per-tool rules, in-process plugins and automatic plugin updates. **The report held.**
21. **Hermes autonomy limits.** Goals allow 250 turns; subagents have no iteration cap; the per-call task and cost ceilings are zero, meaning no ceiling. **The report held.**
22. **Hermes browser approval repair.** `browser_exec` now passes through the whole-script gate. The docs also confirm locally typed CLI, TUI, Desktop and editor turns skip that prompt. **The report held.**
23. **Hermes approval gaps.** Stable’s smart-review prompt broadly calls package installs and Git operations safe. Its `sed` rules cover in-place edits, not `sed`’s separate write command. **The report held.**
24. **Hermes background-review cost.** The code still says each memory or skill review costs about 30,000 tokens. **The report held.**
25. **Hermes browser vault.** Passwords are resolved and filled locally, never returned in tool results, logs or the session database, and registered for later redaction. **The report held.**

## Scores (1–10)

| # | Dimension | Tenant | OpenClaw | Hermes | Decisive evidence |
|---|---|---:|---:|---:|---|
| 1 | Messaging channels and surfaces | 4 | 10 | 9 | **Tenant:** stable still has Discord and iMessage; Telegram is an untested release-candidate feature. **OpenClaw:** 33 channels, voice, mobile, desktop and wearable surfaces in stable. **Hermes:** 21 bundled adapters, catalog channels, store-listed mobile apps and four live-voice engines; recent mobile and WhatsApp faults keep it below 10. |
| 2 | Tool execution | 8 | 9 | 9 | **Tenant:** persistent Python, background processes and a repaired container sandbox are stable; no PTY, while ordinary Linux and Windows commands run on the host. **OpenClaw:** PTY, durable processes, Code Mode, several sandboxes and resource controls, weakened by permissive defaults and synchronous node work. **Hermes:** PTY, persistent Python, scripts calling tools, background processes and several backends; host execution remains the default. |
| 3 | Browser and computer use | 6 | 9 | 9 | **Tenant:** stable computer use asks per action on macOS and Windows, but has no Linux, coordinate browser clicks or takeover; strict servers can reject its stable schema. **OpenClaw:** mature browser with human handoff plus desktop control, though computer actions get no per-action prompt and Windows remains uneven. **Hermes:** browser vault, Bot Screen takeover and three-OS computer use; `browser_exec` still runs on the host and skips the whole-script prompt for locally typed turns. |
| 4 | Memory and personalization | 8 | 8 | 6 | **Tenant:** rich tiered memory, source inspection and fleet snapshots; it needs a separate embedder and has no vector index, while several stable faults are fixed only in RCs. **OpenClaw:** broad, inspectable stores, Active Memory and Knowledge; Dreaming and quarantine were removed, trading automation and protection for predictability. **Hermes:** built-in memory remains two small files plus session search; richer memory needs a plugin. |
| 5 | Extensibility (skills, plugins, MCP) | 6 | 9 | 9 | **Tenant:** good MCP and versioned skills, but stable does not run skill scripts and has no marketplace. **OpenClaw:** broad plugin SDK, ClawHub, Templates and MCP in both directions, with in-process plugins and high SDK churn. **Hermes:** 3,334 pinned catalog entries, a beta SDK and full MCP; automatic in-process third-party updates add upkeep and trust risk. |
| 6 | Autonomy and scheduling | 6 | 9 | 8 | **Tenant:** cron and goals work, but stable lacks the webhook and per-job controls and lets agent tools alter schedules without approval. **OpenClaw:** rich triggers, delivery, conditions, catch-up and automation reviews. **Hermes:** strong cron, Inbox, goals, loops and webhooks; 250-turn goals and absent default spend ceilings are poor newcomer defaults. |
| 7 | Multi-agent and delegation | 8 | 8 | 9 | **Tenant:** helpers plus a real fleet acceptance record, immutable machine ceilings and rollout with rollback; default spend limits and helper worktrees are missing. **OpenClaw:** strong local subagents, Swarm, nodes, SSH machines and monitoring, but no central rollout or policy plane. **Hermes:** durable worktree subagents, saved machines, central configuration and Update all instances; no machine identity enrollment or staged groups. |
| 8 | Model flexibility and local LLMs | 8 | 9 | 9 | **Tenant:** solid local/OpenAI-compatible support and token counting; Gemini and OpenRouter are RC-only and untried, while stable Claude Code escapes Tenant’s controls. **OpenClaw:** 78 provider manifests, managed local-model setup and broad subscription sign-in. **Hermes:** 37 bundled providers, catalog providers, routing and managed llama.cpp; local/custom routes retain several open bugs. |
| 9 | Security and safe defaults | 6 | 4 | 4 | **Tenant:** asking defaults, a separate computer category, process protection and fleet ceilings remain best here. The scored stable has at least ten faults fixed only in RCs, including unapproved scheduling, truncated fleet approval text and Claude Code tools outside its boundary; Linux and Windows host execution remains default. **OpenClaw:** host exec without prompts, sandbox off, plugins in-process and automatic skills unchanged; revocation and command parsing tightened, but memory quarantine was removed. **Hermes:** the browser gate was repaired, but host execution, model-judged approval and in-process auto-updating plugins remain; the `sed` CVE path and repository-rule worm report affect stable. Live CVE and issue states were not checked by me. |
| 10 | Observability and operations | 9 | 8 | 8 | **Tenant:** detailed event book, chained logs, doctor, signed updates, rollback and release smoke remain leader class. **OpenClaw:** rich UI, audit ledger, telemetry options and backups, but 15 of 16 stables reportedly fix update or start failures; not checked by me. **Hermes:** good diagnostics, OTLP, update receipts and rollback, with open updater faults and hidden cost totals; issue states not checked by me. |
| 11 | Install, setup UX and cross-platform | 7 | 9 | 9 | **Tenant:** static binaries, checksum/signature verification, setup, doctor and services on three OSes; no package manager, notarisation or system-wide Linux service. **OpenClaw:** many install paths and polished macOS/Linux support, with Node and Windows update pain. **Hermes:** script, signed desktop bundles, Docker, Nix, Termux and keyless setup; large downloads and several open updater P1s stop a 10. Endpoint and issue claims were not checked by me. |
| 12 | Engineering quality and reliability | 6 | 5 | 5 | **Tenant:** no direct pushes, enforced checks, live sandbox CI and real-machine records improve process; zero reviewed PRs, huge fast merges, comment removal and many stable faults keep it at 6. The organiser’s green test run was on RC `main`, not stable, and was not checked by me. **OpenClaw:** quick repair and extensive CI, offset by extreme churn, rising issues and recurring update/state faults. **Hermes:** heavily tested and responsive, but six of ten stables reportedly shipped over failed release runs, P1s rose from 8 to 23, and bugs grew 13%; live figures not checked by me. |
| 13 | Docs, community and ecosystem | 5 | 9 | 9 | **Tenant:** community files and versioned docs improved, but it still has no visible outside user, issue, review or marketplace; the main README advertises RC features to stable installers. **OpenClaw:** extensive docs, Foundation governance, ClawHub and a very large user community. **Hermes:** detailed docs, a large catalog and large community, with stale version text and overwhelming issue/PR queues. Live popularity figures were not checked by me. |
| 14 | Self-improvement loop | 6 | 8 | 8 | **Tenant:** stable has memory, profile and skill jobs without a fitness baseline; RC5 adds held-back checks, repeated grading and automatic job-change reversion, but it is one day old, off until configured and not in stable. **OpenClaw:** automatic learned-skill editing with history and undo plus automation-review offers; no outcome gate. **Hermes:** skill and memory reviews, curator and rollback ledger; about 30K tokens per review and no test that a learned skill helps. |

## Changes from the 2026-12-08 card

| # | Dimension | Product | Was | Now | Why |
|---|---|---|---:|---:|---|
| 9 | Security and safe defaults | Tenant | 7 | 6 | New evidence shows the scored stable contains at least ten faults fixed only in release candidates. Two decisive ones are directly visible: `cron_add` changes schedules without approval, and Claude Code starts without tool restrictions. Asking defaults and machine ceilings keep it above the rivals. |
| 14 | Self-improvement loop | Tenant | 5 | 6 | RC5 adds a real measured loop: held-back checks, repeated before/after runs and watched scheduled-job changes that revert themselves. It gets only one point because it is pre-release, one day old, off until configured and has no shipped fitness baseline. |

Every other score stayed anchored. I found no correction to an anchor score based solely on evidence already available on 2026-12-08.

## Overall

Weights are unchanged from the anchor and sum to 100: Install/setup 12, Engineering reliability and upgrade pain 12, Security defaults 10, Docs/community 10, Channels 8, Tool execution 8, Model flexibility and local LLMs 8, Observability 7, Memory 6, Extensibility 6, Autonomy 5, Browser 4, Multi-agent 2, Self-improvement 2.

Weighted sums, in that order:

- **Tenant:** 7×12 + 6×12 + 6×10 + 5×10 + 4×8 + 8×8 + 8×8 + 9×7 + 8×6 + 6×6 + 6×5 + 6×4 + 8×2 + 6×2 = 84 + 72 + 60 + 50 + 32 + 64 + 64 + 63 + 48 + 36 + 30 + 24 + 16 + 12 = **655**, or **6.55**.
- **OpenClaw:** 9×12 + 5×12 + 4×10 + 9×10 + 10×8 + 9×8 + 9×8 + 8×7 + 8×6 + 9×6 + 9×5 + 9×4 + 8×2 + 8×2 = 108 + 60 + 40 + 90 + 80 + 72 + 72 + 56 + 48 + 54 + 45 + 36 + 16 + 16 = **793**, or **7.93**.
- **Hermes:** 9×12 + 5×12 + 4×10 + 9×10 + 9×8 + 9×8 + 9×8 + 8×7 + 6×6 + 9×6 + 8×5 + 9×4 + 9×2 + 8×2 = 108 + 60 + 40 + 90 + 72 + 72 + 72 + 56 + 36 + 54 + 40 + 36 + 18 + 16 = **770**, or **7.70**.

The cost-of-ownership step and all three adjustment sizes are unchanged from the anchor.

| Product | Weighted | Cost-of-ownership adjustment | Overall |
|---|---:|---|---:|
| OpenClaw | 7.93 | −0.20: Dreaming is gone, but self-learning, large-prompt prewarms, idle summaries, Active Memory and automation reviews still spend tokens without a direct request. Fifteen of sixteen stables reportedly fix update or start failures. | **7.73** |
| Hermes | 7.70 | −0.20: background reviews remain about 30K tokens each; prompt suggestions add requests; goals allow 250 turns; subagents lack a default cost ceiling; plugins update automatically and the service starts at login. | **7.50** |
| Tenant | 6.55 | −0.10: distillation and profile synthesis run every 10 and 15 minutes, no default team-run spend ceiling exists, and full-install prompt cost remains unmeasured. | **6.45** |

OpenClaw leads. Hermes is 0.23 behind. Tenant is 1.05 behind Hermes.

## Wins over the rest

**Tenant, ranked by importance to a newcomer:**

1. **Dangerous actions ask by default.** Nine categories ask on local surfaces; computer use is separately switched off and then asks per action. OpenClaw defaults to host execution without prompts, while Hermes delegates flagged commands to a model. **Stable default; likely 9–18 months.**
2. **Managed machines keep limits the master cannot lift.** Each machine has its own ceiling and chained audit log, and verifies rollout with rollback. **Stable option after fleet setup; likely 6–12 months.**
3. **Small security decisions are machine-verified.** Stable verifies three decision cores; the RC verifies more. Neither rival reports an equivalent verifier in CI. **Stable default for covered paths; likely 6–12 months.**
4. **Process-memory protection is always on.** Same-user debugger and memory-reading resistance is built in without a switch. **Stable default; likely 6–12 months.**
5. **Container background jobs end with Tenant.** A heartbeat supervisor ends the container when Tenant dies. **Stable option requiring a container profile; likely 3–6 months.**
6. **Pinned post-quantum machine transport.** Fleet and peer links use pinned ML-KEM/ML-DSA identities. **Stable once those services are enabled; likely 6–12 months.**

**OpenClaw:**

- **Reach:** 33 channels, telephony, meeting plugins and native phone and wearable nodes. **Stable options.**
- **Extended-stable releases with backports.** Neither rival offers an equivalent channel. **Stable option.**
- **PostgreSQL 16–19 for core stores.** **Stable option.**
- **Packaged headless nodes update when idle and fall back if they fail to reconnect.** **Stable default for those nodes.**
- **Agent Templates combine instructions, files, plugins, skills, MCP and automations for registry sharing.** **Stable option, enabled by default.**

**Hermes:**

- **Password-manager browser sign-in without exposing passwords to the model.** Passwords never enter results, logs or session storage. **Stable option.**
- **Pinned plugin catalog with data-flow disclosures and trust tiers.** **Stable default catalog behaviour.**
- **Per-MCP-tool prices and spend limits.** **Stable option per server.**
- **A skill-revocation list that disables installed copies.** **Stable default.**
- **Unattended turns refuse merges, releases and default-branch pushes.** **Stable default.**
- **Managed llama.cpp work that waits for an idle GPU before background review.** **Stable option.**

## Gaps

| # | Dimension | Tenant | Leader | Gap | What is missing | Smallest change worth one point |
|---|---|---:|---|---:|---|---|
| 1 | Channels | 4 | OpenClaw 10 | 6 | Stable Telegram, Slack, WhatsApp, Signal, email, voice and mobile apps | Release Telegram after a real-service acceptance run |
| 2 | Tool execution | 8 | OpenClaw/Hermes 9 | 1 | PTY and interactive programs; confinement by default outside macOS | Add a PTY and make one Linux sandbox path part of setup |
| 3 | Browser and computer use | 6 | OpenClaw/Hermes 9 | 3 | Browser coordinate actions, full-page capture, human takeover and Linux desktop control | Ship browser takeover in stable |
| 5 | Extensibility | 6 | OpenClaw/Hermes 9 | 3 | Stable skill scripts, a registry and a third-party extension ecosystem | Move tested skill-script support into stable |
| 6 | Autonomy | 6 | OpenClaw 9 | 3 | Stable webhook and per-job controls, mail/file triggers and a watchdog | Release the authenticated webhook and approval-gated schedule tools |
| 7 | Multi-agent | 8 | Hermes 9 | 1 | Helper worktrees and default spend ceilings | Give every coding helper its own worktree |
| 8 | Models | 8 | OpenClaw/Hermes 9 | 1 | Stable, tested Gemini and OpenRouter presets; safe Claude Code isolation | Release the presets after live calls and restrict Claude Code’s tools |
| 11 | Install | 7 | OpenClaw/Hermes 9 | 2 | Package managers, notarisation, Docker image and a system-wide Linux service | Add Homebrew and winget packages plus notarisation |
| 13 | Docs and community | 5 | OpenClaw/Hermes 9 | 4 | Outside users, outside review, a marketplace and release-accurate front-page text | Make the README describe stable, then get one outside issue or PR reviewed publicly |
| 14 | Self-improvement | 6 | OpenClaw/Hermes 8 | 2 | A stable release, longer proof, shipped baseline and safer apply default | Release the loop with “ask” as the default for kept changes |

The three highest-leverage gaps are:

1. **Channels: 6 × 8 = 48.** A newcomer wants the agent in familiar communication tools.
2. **Docs and community: 4 × 10 = 40.** The technical docs are substantial; outside use and outside review are missing.
3. **Install and distribution: 2 × 12 = 24.** Familiar packages and notarisation reduce setup and trust costs.

## Where I am least sure

1. **Tenant security, 6.** Asking defaults remain materially better than both rivals. I moved it down because several severe stable faults are fixed only in RCs. A reader who separates implementation defects from default posture could hold 7.
2. **Tenant self-improvement, 6.** The RC loop has better evaluation machinery than either rival describes, but it is one day old and absent from the default stable install. A strict rule-1 reading could leave it at 5.
3. **Hermes engineering quality, 5.** The newest CI trend reportedly improved to 97%, and the project fixes severe faults quickly. Six waived stable release runs, rising P1s and three bugs opened per one closed argue against moving up. I could not check those live figures myself.

## Found along the way

No claim in the reports or audit failed my code checks.

The checks did confirm two newcomer-facing product-documentation problems already identified in the reports: Tenant’s main README advertises RC-only features beside a stable installer, and OpenClaw’s current memory documentation says Dreaming was removed after stable 12.15 even though the report places the actual stable removal at 12.21.