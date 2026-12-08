# Judge C: buyer's guide lens, scored by Codex (2026-12-01)

## Organiser's note

**Who this judge is.** OpenAI `gpt-5.6-sol`, run through the Codex CLI (version 0.144.3) at reasoning effort `xhigh`. The 2026-10-02 and 2026-11-13 reviews do not record which model scored this lens; this is its first run on an OpenAI model. The card below calls itself "OpenAI GPT-5 Codex"; the run log shows the model named here. The CLI's configured model, `gpt-6-astra`, needs a newer CLI than the one installed, so the newest model this CLI accepts was used.

**Method.** One non-interactive Codex run in read-only mode, started in the Tenant worktree at `a8d96a09`. It was given the rubric, the 2026-11-13 Judge C card as its anchor, the referee notes and the three evidence reports, and told to spot-check before scoring. It ran 36 read-only commands against Tenant's code and the two rival clones and used 136,655 tokens. It changed no file.

**Limits.** No network. Whether install endpoints answer came from the organiser's own check on 2026-12-02 03:51 UTC, which it cites. It could not recount Hermes's adapters at the stable tag, because the clone is shallow.

**Arithmetic.** Re-added by the organiser: the weighted sums 663, 793 and 782 are right. Note one change of method inside this card: it takes 0.10 off Tenant in the cost-of-ownership step, where the 2026-11-13 card took nothing off, because background jobs that call a model are on by default.

The text from "Spot checks" down is the model's reply, unedited apart from dropping its title line.

Lens: a technical newcomer choosing a self-hosted agent today, with extra weight on usability, ownership cost, maintenance and maturity.
I scored the three products across all 14 dimensions from the required reports and read-only source checks. I did not build, test or install them, had no network, and relied on the organiser's 2026-12-02 endpoint record for availability; I did not inspect other current-run cards.

## Spot checks

1. **Tenant availability and installer:** The organiser’s check returned 200 for the public repository, both install scripts, checksums and docs; `v0.3.0` is a non-prerelease with six platform archives. `scripts/install.*`, `.github/workflows/release.yml` and `.goreleaser.yaml` confirm checksum verification, per-release stamping and three-OS install/update smoke. **The report held up.**
2. **Tenant fleet is released, not just on `main`:** `git show v0.3.0:cmd/tenant/fleettools.go` contains the 11 advertised `fleet_*` tools. The released code also has an operator-owned child ceiling and a hash-chained audit written before calls run; remove-and-wipe remains beta-only and is not credited. **The report held up.**
3. **Tenant defaults and token cost:** `cmd/tenant/serve.go:73-76` and `commands.go:1766-1772` enable self-improvement by default, with 10-minute distillation and 15-minute profile synthesis; interactive exec still selects the host while the approval broker defaults every category to ask. **The report held up, and it shows that the previous card understated Tenant’s background-token cost.**
4. **OpenClaw security defaults:** `exec-approvals-config.ts:94-96` still says `security="full"` and `ask="off"`; `sandbox/config.ts:220` and the sandbox docs still default confinement off. **The report held up.**
5. **OpenClaw setup gain versus upgrade pain:** The 11.10 changelog confirms background-service setup, immediate provider-key verification and entry into a working chat. The 11.5, 11.6, 11.7, 11.11 and 11.13 changelogs independently confirm blocked, stopped, stuck and schema-crossing update failures. **The report held up.**
6. **OpenClaw background cost:** Dreaming defaults true, Skill Workshop defaults to `auto`, Active Memory defaults on for personal installs and Swarm is enabled by default. **The report held up.**
7. **Hermes newcomer path and ecosystem:** The organiser’s check found a working installer and latest `v0.23.5`; the quickstart asks one model question and offers a keyless free tier. The clone contains 2,788 catalog YAML entries and 21 platform adapters on `main`. **The report held up for the checked claims; I could not independently recount the 26 adapters in stable because the shallow clone lacks that tag object.**
8. **Hermes defaults, delegation and cost:** `config_defaults.py` still selects local host execution, smart LLM approvals and in-process plugins. Durable subagent records exist in `agent/subagents/resumable.py`, while `turn_finalizer.py` still estimates about 30K tokens per background review. **The code claims held up; stable shipment of the durable-subagent change was not independently rerun.**

## Scores (1–10)

| # | Dimension | Tenant | OpenClaw | Hermes | Justification (decisive evidence) |
|---|---|---:|---:|---:|---|
| 1 | Messaging channels and surfaces | 4 | 10 | 9 | Tenant remains at Discord, iMessage and local surfaces. OpenClaw has 33 channels plus native mobile, wearable, voice and meeting surfaces; Hermes has 26 adapters in stable, voice, Desktop, Webapp and group chats. |
| 2 | Tool execution | 7 | 9 | 9 | Tenant has solid files, atomic edits and background processes, but no PTY, code kernel or sandboxed background jobs. Both rivals have PTYs, mature process control and code execution; Hermes also has six core backends. |
| 3 | Browser and computer use | 5 | 9 | 9 | Tenant can see screenshots but remains locator-only and has no desktop control. OpenClaw adds browser handoff to a mature browser/computer stack; Hermes keeps Bot Screen takeover and model-hidden password-manager sign-in. |
| 4 | Memory and personalization | 8 | 8 | 6 | Tenant retains tiered hybrid memory and adds encrypted per-machine fleet memory, though vectors remain brute-force and need a separate embedder. OpenClaw’s opt-in Knowledge system is now stable; Hermes’s built-in memory remains limited to 2,200 and 1,375 characters. |
| 5 | Extensibility (skills, plugins, MCP) | 6 | 9 | 9 | Tenant adds an optional 1Password plugin, but still lacks a hub and does not execute skill scripts. OpenClaw has mature MCP and ClawHub; Hermes has a SHA-pinned catalog with 2,685 entries in stable and 2,788 on `main`. |
| 6 | Autonomy and scheduling | 6 | 9 | 8 | Tenant has cron, goals and fleet targets but no webhook, file or event trigger. OpenClaw combines schedules, mail, webhooks, MCP events and conditions; Hermes has robust cron, missed-run handling and Kanban but less trigger reach. |
| 7 | Multi-agent and delegation | 8 | 8 | 9 | Tenant’s released fleet adds strong multi-machine tools, approvals, audit and rollouts, but local subagents still share a workspace and lack default spend limits. OpenClaw has rich subagents and cloud workers but no fleet plane; Hermes now has restart-surviving, worktree-isolated, pluggable delegation. |
| 8 | Model flexibility and local LLMs | 8 | 9 | 9 | Tenant supports local vLLM and OpenAI-compatible services, Anthropic, vision and fallback routing, but lacks common first-class presets. OpenClaw has 76 provider manifests; Hermes has 38 providers and a managed llama.cpp runtime. |
| 9 | Security and safe defaults | 7 | 4 | 4 | Tenant asks before sensitive actions and adds default process protection and tightly controlled fleet links, but still executes on the host and recently fixed an approval-classifier bypass. OpenClaw and Hermes retain permissive host defaults and in-process plugins; each added a High advisory this period. |
| 10 | Observability and operations | 9 | 8 | 8 | Tenant’s doctor, backups, logs, verified self-update and fleet rollout UI are now exercised by release smoke. OpenClaw has richer telemetry but continuing update failures; Hermes has polished commands and receipts but open idle-CPU and database-contention problems. |
| 11 | Install, setup UX and cross-platform | 7 | 9 | 9 | Tenant is finally public with working checksum-verifying scripts and three-OS smoke, but lacks package-manager, Docker and notarized distribution. OpenClaw’s setup now verifies the provider and installs a background service; Hermes offers the broadest paths and a one-question keyless start. |
| 12 | Engineering quality and reliability | 7 | 5 | 6 | Tenant has disciplined CI, extensive tests and release smoke, balanced by 20 tags, flaky runs and many field fixes in 18 days. OpenClaw’s backlog reversed and nine of ten stable releases fixed update or start failures; Hermes had four clean stable patches and slower backlog growth, though bugs still accumulate. |
| 13 | Docs, community and ecosystem | 5 | 9 | 9 | Tenant now has a public repo, versioned 56-page site and substantial runbooks, but no demonstrated outside users or contributors. Both rivals have hundreds of thousands of stars, thousands of contributors and large documentation ecosystems. |
| 14 | Self-improvement loop | 5 | 8 | 8 | Tenant’s loop is still heuristic, partly disabled and missing its fitness baseline. OpenClaw has automatic learned-skill versioning and undo; Hermes has active review, mutation history and rollback, though neither rival gates changes on measured improvement. |

## Changes from the 2026-11-13 card

| # | Dimension | Product | Was | Now | Why |
|---|---|---|---:|---:|---|
| 7 | Multi-agent and delegation | Tenant | 6 | 8 | Fleet shipped in `v0.3.0` with 11 tools, per-machine approvals, child ceilings, audit, update rollouts and encrypted machine memory. |
| 11 | Install, setup UX and cross-platform | Tenant | 4 | 7 | Starting from the referee’s 4: the repository is public, Latest carries working scripts and archives, and release smoke installs and updates on three OSes. |
| 13 | Docs, community and ecosystem | Tenant | 4 | 5 | The public repository and versioned documentation make it a real obtainable product, but outside community evidence remains absent. |
| 11 | Install, setup UX and cross-platform | OpenClaw | 8 | 9 | Setup now verifies the first provider key, enters a working chat and offers a persistent background service; native Windows support also improved. |
| 12 | Engineering quality and reliability | OpenClaw | 6 | 5 | Update or start fixes appeared in nine of ten stable releases while issue and PR backlogs grew 15% and 22%. |
| 7 | Multi-agent and delegation | Hermes | 8 | 9 | Durable subagents now survive gateway restarts and retain Hermes’s worktree isolation, live control and pluggable delegation. |
| 12 | Engineering quality and reliability | Hermes | 5 | 6 | Starting from the referee’s 5: four stable patches were correctly built and not pulled, no breaking change was announced, and backlog growth slowed from 40% to 5.7%. |

Cells I looked at hard and held:

- **Tenant #9 (7):** process protection and fleet transport are meaningful, but they do not replace default confinement; the released approval bypass also limits confidence.
- **Tenant #12 (7):** test and release discipline improved, but field defects and extreme tag churn prevent an increase.
- **OpenClaw #10 (8):** the updater was structurally reworked, yet failures continued through the latest stable releases.
- **Hermes #9 (4):** the destructive `osascript` case was fixed quickly, but only narrowly; host execution, smart approval and in-process plugins remain the defaults.
- **Hermes #11 (9):** the new free-tier setup improves an already leader-class score, while Windows Desktop failures prevent a 10.

## Overall

Weights, unchanged and summing to 100:

- Install/setup: 12
- Engineering reliability and upgrade pain: 12
- Security defaults: 10
- Docs/community: 10
- Channels: 8
- Tool execution: 8
- Model flexibility and local LLMs: 8
- Observability: 7
- Memory: 6
- Extensibility: 6
- Autonomy: 5
- Browser: 4
- Multi-agent: 2
- Self-improvement: 2

Weighted sums, in that order:

- **Tenant:** 7×12 + 7×12 + 7×10 + 5×10 + 4×8 + 7×8 + 8×8 + 9×7 + 8×6 + 6×6 + 6×5 + 5×4 + 8×2 + 5×2 = **663**, or **6.63**.
- **OpenClaw:** 9×12 + 5×12 + 4×10 + 9×10 + 10×8 + 9×8 + 9×8 + 8×7 + 8×6 + 9×6 + 9×5 + 9×4 + 8×2 + 8×2 = **793**, or **7.93**.
- **Hermes:** 9×12 + 6×12 + 4×10 + 9×10 + 9×8 + 9×8 + 9×8 + 8×7 + 6×6 + 9×6 + 8×5 + 9×4 + 9×2 + 8×2 = **782**, or **7.82**.

| Product | Weighted | TCO adjustment | Overall | Last run |
|---|---:|---|---:|---:|
| OpenClaw | 7.93 | −0.20: Dreaming, Active Memory and automatic skill review remain background costs; nine of ten stable releases carried update/start fixes, and schema changes complicate rollback. | **7.73** | 7.7 |
| Hermes | 7.82 | −0.15: the last measurement found about 12K fixed prompt tokens per call, code estimates 30K per background review, and idle CPU remains open; the clean stable-release period partly offsets this. | **7.67** | 7.5 |
| Tenant | 6.63 | −0.10: self-improvement is on by default with 10- and 15-minute jobs, and team runs still lack a spend ceiling; verified self-update and a cache-stable tool set reduce maintenance cost. | **6.53** | 6.3 |

OpenClaw remains the broadest practical choice, but only narrowly: Hermes is easier to start and had the healthier release period. Tenant is now genuinely obtainable and installable, yet its absent community and narrow channel reach remain large buyer risks.

## Wins over the rest

**Tenant, ranked for a newcomer:**

1. **Safer interactive defaults:** every sensitive category asks, with process-memory protection on by default; both rivals default to host execution under weaker approval postures. **Default, released; likely a 9–18 month lead** because matching it requires rivals to change compatibility-sensitive defaults.
2. **Safety-focused fleet control:** per-machine approvals, an operator-owned ceiling the master cannot lift, child-side hash-chained audit and encrypted machine memory are stronger than either rival’s multi-machine controls. **Option after fleet setup, released in `v0.3.0`; likely a 6–12 month lead.**
3. **Pinned post-quantum machine transport and tamper-evident audit:** fleet and peer links use mutually pinned ML-KEM/ML-DSA transport, while security and fleet logs expose chain verification. **Default once those optional services are enabled, released; likely a 6–12 month lead.**

**OpenClaw:**

- **Unmatched reach:** 33 channels, native mobile and wearable nodes, telephony and meeting plugins are clearly broader than both rivals. **Mostly bundled options, released.**
- **Extended-stable channel:** it alone offers an LTS-equivalent line with backported security fixes. **Optional release channel, available today.**
- **PostgreSQL-backed operation:** state, agents and logs can use a supported PostgreSQL store with multi-version conformance. **Option, released.**

**Hermes:**

- **Best newcomer distribution:** one-question keyless setup plus signed MSIX/Microsoft Store, macOS, Docker, Nix and Termux paths is broader and easier than both rivals. **Default install paths, released.**
- **Best-governed extension catalog:** roughly 2,800 SHA-pinned entries carry data-flow disclosures and official, verified or community tiers. **Default catalog behavior, released.**
- **Best local-model appliance path:** a managed llama.cpp runtime selects for hardware and defers review work until the GPU is idle. **Option, released.**
- **Per-tool spending controls:** declared prices and limits for paid MCP tools remain enforced even in YOLO mode. **Option per priced tool, enforced by default once declared.**

## Gaps

| # | Dimension | Tenant | Leader | Gap | What is missing | Smallest change worth one point |
|---|---|---:|---|---:|---|---|
| 1 | Messaging channels and surfaces | 4 | OpenClaw 10 | 6 | Mainstream Telegram, Slack, WhatsApp or Signal reach; voice and mobile surfaces. | Ship and support Telegram in a stable release. |
| 2 | Tool execution | 7 | OpenClaw/Hermes 9 | 2 | PTY sessions, a persistent code runner and background work under confinement. | Add a cross-platform PTY with process-registry integration. |
| 3 | Browser and computer use | 5 | OpenClaw/Hermes 9 | 4 | Coordinate-aware visual actions and general desktop control. | Add screenshot-coordinate clicking with safe takeover. |
| 5 | Extensibility | 6 | OpenClaw/Hermes 9 | 3 | Executable standard skills, a catalog and a third-party plugin story. | Execute skill-declared scripts behind existing trust and approval controls. |
| 6 | Autonomy and scheduling | 6 | OpenClaw 9 | 3 | Webhook, mail, MCP-event and file/event triggers. | Add one stable authenticated webhook trigger. |
| 7 | Multi-agent and delegation | 8 | Hermes 9 | 1 | Isolated child workspaces and default resource budgets. | Give each local child an isolated worktree by default. |
| 8 | Model flexibility and local LLMs | 8 | OpenClaw/Hermes 9 | 1 | First-class presets for common hosted aggregators and clouds. | Add tested Gemini, OpenRouter and Bedrock presets. |
| 11 | Install, setup UX and cross-platform | 7 | OpenClaw/Hermes 9 | 2 | Package-manager, container and notarized distribution. | Add smoke-tested Homebrew and winget packages plus macOS notarization. |
| 13 | Docs, community and ecosystem | 5 | OpenClaw/Hermes 9 | 4 | External users, contributors, reviews and normal community entry points. | Add contribution/templates/support paths and obtain an externally reviewed release or PR. |
| 14 | Self-improvement loop | 5 | OpenClaw/Hermes 8 | 3 | A shipped fitness baseline, outcome scoring and rollback tied to evaluation. | Ship the missing baseline and require an eval improvement before accepting a learned skill. |

The three highest-leverage gaps:

1. **Channels: 8×6 = 48 weighted points.** Tenant still misses the places newcomers already communicate; even one polished mainstream adapter would improve daily usefulness.
2. **Docs/community: 10×4 = 40 weighted points.** The files are now adequate, but there is no outside validation, help network or maintenance redundancy.
3. **Install/distribution: 12×2 = 24 weighted points.** The one-liners work, but familiar package and container paths would reduce newcomer trust and upkeep friction.

## Where I am least sure

1. **Tenant #7, 8:** the released fleet design is unusually complete, but real-machine duration and scale are barely documented. A difficult first fleet deployment would make this a 7.
2. **OpenClaw #12, 5:** the update evidence and backlog direction are poor, but I did not run the new updater, and the project’s size may make issue counts look worse than user-level reliability.
3. **Hermes #12, 6:** the stable-release period clearly improved, yet the enormous growing bug backlog, uneven early-period CI and unreleased restructuring could justify leaving the referee’s 5 unchanged.