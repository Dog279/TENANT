# Judge D: DeepSeek on the DGX ring, no lens (2026-12-01)

**Who this judge is.** `DeepSeek-V4.1-Flash-1017-NVFP4`, served by vLLM on the operator's four-node DGX Spark ring (the `dgx` provider in Tenant's own configuration). It is the same model and the same set-up as Judge D on 2026-11-13.

**Lens.** None. All 14 capabilities carry equal weight.

**Method.** One call to the model's chat API with the rubric and the three 2026-12-01 evidence reports in full (38,019 prompt tokens; 18,408 completion tokens, of which 15,328 were reasoning; temperature 0 requested; 521 seconds). The rubric's section on anchoring was removed before the call, so it saw no earlier scores and no other judge's card. The text from "Scores" down is the model's reply, unedited.

**Limits.** This judge could not open the code or the web, so it made no spot-checks: it scores only what the reports say. That matters more this run than last. Where the Tenant report says "no change since 2026-11-13" and does not describe the capability again (running commands, memory, model choice), this judge had less to go on than the anchored judges, who also read the 2026-11-13 cards. Its Tenant scores on those three rows are the lowest of the four. It is one call, so one sample.

**Arithmetic.** Re-added by the organiser from its own table: 83, 112 and 109 out of 140 are right.

## Scores
| # | Dimension | Tenant | OpenClaw | Hermes | Decisive evidence |
|---:|---|---:|---:|---:|---|
| 1 | Messaging channels and surfaces | 4 | 9 | 8 | Tenant has Discord/iMessage plus local UIs only, with no Telegram/Slack/WhatsApp. OpenClaw has 33 channels plus native apps/device nodes; Hermes has 26 stable adapters plus desktop/web/Termux, though `main` is moving five out. |
| 2 | Tool execution (shell, files, code, background processes) | 5 | 9 | 9 | Tenant has shell/files/process and a hardened read-only classifier, but no PTY, code runner or sandboxed background jobs, and defaults to host. OpenClaw and Hermes both have PTY, background jobs and deeper execution modes, though both default permissively. |
| 3 | Browser and computer use | 5 | 9 | 9 | Tenant has headless Chrome with text/CSS locators and screenshots only. OpenClaw adds managed/attached Chrome, computer use and browser handoff; Hermes adds cloud browsers, cua computer use, Bot Screen human takeover and password-manager sign-in. |
| 4 | Memory and personalization | 6 | 8 | 6 | Tenant has core tiers, FTS plus brute-force vector scan, compaction and encrypted fleet memory, but needs a separate embedder. OpenClaw has multiple stores, default Active Memory and Dreaming plus opt-in Knowledge; Hermes has small built-in MEMORY/USER, FTS5 search, compaction and external memory plugins, with a cross-profile search bug. |
| 5 | Extensibility (skills, plugins, MCP) | 5 | 9 | 9 | Tenant has 15 first-party plugins, MCP client/server, skills and 1Password, but no hub/registry or third-party plugin API. OpenClaw has 186 plugin manifests, 52 skills, MCP relay/events and ClawHub; Hermes has 44/141 skills, a 2,788-entry SHA-pinned catalog with disclosures, and MCP with OAuth/prices. |
| 6 | Autonomy and scheduling | 6 | 9 | 8 | Tenant has cron plus fleet targeting but no webhook/file-watch/heartbeat triggers, and exec-capable cron is off unless allowed. OpenClaw has automations with webhooks, mail/MCP event triggers, conditions and migrated heartbeat; Hermes has cron with catch-up, self-healing, Kanban, goal/loop and a cron plugin API. |
| 7 | Multi-agent and delegation (managing other machines counts here) | 8 | 7 | 7 | Tenant's fleet drives other machines with per-machine approvals, child ceilings, audit and rollouts, though real-machine evidence is thin. OpenClaw has default Swarm, blind subagent eval, cloud workers and A2A/Reef but removed fleet management; Hermes has durable subagents, multi-connection Desktop, remote config and A2A/Bot Mode, but no cross-machine command/update plane. |
| 8 | Model flexibility and local LLMs | 6 | 9 | 9 | Tenant supports vLLM, Anthropic, Claude Code and echo with fallback/router, but lacks first-class Gemini/OpenRouter/Bedrock/Vertex/Azure. OpenClaw has 76 provider manifests/97 ids, many new models and failover; Hermes has 38 provider plugins, managed llama.cpp, fallbacks and caching. |
| 9 | Security and safe defaults | 7 | 4 | 4 | Tenant has ask-by-default approvals on local surfaces, process protection, post-quantum fleet TLS and audit, but host execution and unconfined Linux/Windows cron remain. OpenClaw defaults to full host exec with no prompt, sandbox off, in-process plugins and 723 GHSAs; Hermes defaults to smart LLM-judged approvals, local host execution, in-process plugins, unscanned agent skills and a stable Chromium KEV miss. |
| 10 | Observability and operations | 8 | 7 | 7 | Tenant has doctor/log book/backups/Security audit, Update page, fleet log/update status and a green three-OS release smoke. OpenClaw has Control UI, audit ledger, OTel/Prometheus and PostgreSQL stores but update/start failures in nine of ten stable releases; Hermes has doctor/status/logs/prompt-size/update receipts but idle CPU and DB-mutex issues and hidden token analytics. |
| 11 | Install, setup UX and cross-platform | 6 | 9 | 9 | Tenant now has working public one-liners, three-OS release smoke, Update page and self-restart, but no Homebrew/Docker/packages/notarisation and no outside users. OpenClaw has npm, Quick Start service, Windows Hub/native apps and stable+LTS but pipe-to-shell and Windows update failures; Hermes has install.sh, MSIX/Store, signed macOS, Termux, Docker, Nix and one-question setup but stale Desktop bundle and Windows start issues. |
| 12 | Engineering quality and reliability | 7 | 6 | 7 | Tenant has ~220K production and ~194K test Go lines, 52 fuzz targets and three-OS required CI, but 4/36 main runs red and field defects. OpenClaw has huge test/CI/release evidence but update regressions and open issues/PRs up 15%/22%; Hermes shipped four stable patches with no bad release and ~66K tests, but open bugs rose 5.7% and early CI was poor. |
| 13 | Docs, community and ecosystem | 5 | 9 | 9 | Tenant has a 56-page docs site and runbooks but 0 stars/forks/issues, no contributing guide/templates and one contributor. OpenClaw has ~395K stars, ~3.8K contributors, 1,515 docs files and ClawHub; Hermes has ~268K stars, ~7K contributors, 438 docs pages and a 2,788-entry catalog, though with README drift and deferred notes. |
| 14 | Self-improvement loop | 5 | 8 | 8 | Tenant runs distillation/profile/consolidation/heuristic skill induction by default but has no outcome scoring or eval gate and is unchanged for three reviews. OpenClaw has self-learning auto on, Dreaming on, and Skill Workshop with versioning/undo/drafts; Hermes has background skill/memory review, curator, mutation ledger/rollback/locks, but neither has an eval gate. |

## Overall
| Product | Total (of 140) | Mean |
|---|---:|---:|
| Tenant | 83 | 5.93 |
| OpenClaw | 112 | 8.00 |
| Hermes | 109 | 7.79 |

## Wins over the rest
**Tenant (ranked by importance; lead duration estimated)**
1. **Default approvals everywhere** — local surfaces ask for every category, while OpenClaw defaults to no prompt and Hermes to LLM-judged smart approvals. **Default.** Lead likely 12+ months if rivals keep capability-first defaults.
2. **Fleet control with per-machine approvals, child ceiling, audit and encrypted memory** — 11 `fleet_*` tools, rollouts and remove-and-wipe; OpenClaw removed fleet management and Hermes has multi-connection/config but no master command/update plane. **Default when fleet is set up.** Lead likely 6–12 months; complex and real-machine evidence is thin.
3. **Post-quantum mutual-pinned transport** — TLS 1.3 with ML-KEM-1024/ML-DSA-87 and pinned certs for fleet/peers; no rival dossier mentions it. **Default in v0.3.0.** Lead likely 6–12 months.
4. **Process memory protection on by default** — Linux/Windows deny ptrace, memory read, dumps and debugger attach; no rival mentions it. **Default**, though macOS is unproven. Lead likely 6–12 months.
5. **Hash-chained Security log and `tenant security audit`** — tamper-evident audit trail; no rival dossier mentions one. **Default.** Lead likely 6–12 months.

**OpenClaw**
- **Native mobile and wearable apps as device nodes** — iOS, Android Play, Wear OS and watchOS; neither rival has native apps/wearables. **Option/distribution.**
- **Extended-stable LTS-like channel** — v2026.10.34 backports security fixes alongside stable and beta; no rival has an LTS line. **Option.**
- **PostgreSQL as a supported store** — state, agents and logs with PG16–18 conformance CI; no rival lists PostgreSQL support. **Option.**
- **Telephony and meeting plugins** — Voice Call via Plivo/Telnyx/Twilio plus Meet/Teams/Zoom/Slack huddles; no rival lists telephony. **Option.**
- **33-channel breadth** — catalog breadth clearly exceeds Hermes' 26 stable adapters and Tenant's two chat channels. **Default catalog/option.**

**Hermes**
- **Bot Screen human takeover of the agent desktop** — a gateway bot gets its own Linux desktop streamed to Desktop for logins, 2FA or CAPTCHAs; neither rival has desktop takeover. **Option, needs setup.**
- **Password-manager browser sign-in without model seeing the password** — 1Password/Bitwarden/own vault plus Telegram/Discord codes; neither rival describes this. **Option.**
- **Declared per-call MCP tool prices with spend limits enforced in YOLO** — enforced where declared; no rival lists this. **Option per tool, default where declared.**
- **SHA-pinned plugin catalog with data-flow disclosures and official/verified/community tiers** — 2,788 entries; OpenClaw's ClawHub is Alpha with malware history, and Tenant has no hub. **Default for installs.**
- **Managed local llama.cpp runtime with idle-GPU review deferral** — OpenClaw rates local Alpha; Tenant has no managed runtime. **Option.**
- **Signed MSIX/Microsoft Store and Termux distribution** — neither rival lists a store package or Android-terminal install. **Option/default install path.**

## Gaps
| # | Dimension | Tenant | Leader | Gap | What is missing | Smallest change worth one point |
|---:|---|---:|---|---:|---|---|
| 1 | Messaging channels and surfaces | 4 | OpenClaw | 5 | No Telegram, Slack, WhatsApp, Signal, Matrix, email, SMS, voice or mobile app. | Add a first-class Telegram channel with default setup and docs. |
| 2 | Tool execution | 5 | OpenClaw / Hermes | 4 | No PTY, code runner or sandboxed background jobs; host execution default. | Ship PTY shell and a background-process registry behind existing approvals. |
| 3 | Browser and computer use | 5 | OpenClaw / Hermes | 4 | Headless locator/screenshot browser only; no coordinate clicks or desktop control. | Add coordinate click/type actions to the existing Chrome tool. |
| 4 | Memory and personalization | 6 | OpenClaw | 2 | Separate embedder required; vector path is brute-force; less cross-conversation recall. | Bundle a local embedder or make FTS+vector memory work without an extra endpoint. |
| 5 | Extensibility | 5 | OpenClaw / Hermes | 4 | No skills hub/registry, no third-party plugin API, bundled skill scripts are listed not run. | Launch a small signed skills registry with install/scan. |
| 6 | Autonomy and scheduling | 6 | OpenClaw | 3 | No webhook, file-watch or heartbeat triggers; cron exec off by default and unconfined. | Add a webhook trigger to cron jobs. |
| 8 | Model flexibility and local LLMs | 6 | OpenClaw / Hermes | 3 | No first-class Gemini/OpenRouter/Bedrock/Vertex/Azure; fewer local presets. | Add a first-class OpenRouter or Gemini provider preset. |
| 11 | Install, setup UX and cross-platform | 6 | OpenClaw / Hermes | 3 | No Homebrew, Docker, deb/rpm, winget/scoop or notarisation; no outside adoption. | Publish a Docker image or Homebrew tap. |
| 13 | Docs, community and ecosystem | 5 | OpenClaw / Hermes | 4 | Public but 0 stars/forks/issues, no contributing guide/templates, one contributor. | Add community health files and a public roadmap/triage; real users remain the hard gap. |
| 14 | Self-improvement loop | 5 | OpenClaw / Hermes | 3 | No outcome-based skill scoring or eval gate; learning loop unchanged. | Add an eval gate before induced skills are accepted. |

**The three highest-leverage gaps**
1. **#5 Extensibility — gap 4.** Without a hub or third-party plugin API, outside developers cannot add channels, tools or skills; this compounds with the community gap.
2. **#1 Messaging channels — gap 5.** Only Discord and iMessage cap real-world reach; adding Telegram or Slack would be high-visibility and high-use.
3. **#13 Docs, community and ecosystem — gap 4.** The product is public and documented but has no outside users or contributors, so its wins are not discovered or tested in the field.

## Where I am least sure
- **Tenant #7 Multi-agent and delegation = 8.** The fleet is substantial, but real-machine evidence is thin; if only proven stable use counts, this could be 7.
- **OpenClaw #12 Engineering quality and reliability = 6.** Update regressions are severe, but the test/CI base and fast fix rate are large; this could be 5 or 7.
- **Hermes #9 Security and safe defaults = 4.** Hermes fixed one high CVE quickly and has smart approvals, but its default posture is permissive by its own SECURITY.md; this could be 5.