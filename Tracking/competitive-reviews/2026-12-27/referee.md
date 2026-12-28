# Referee ruling (2026-12-27)

The referee ran because the four judges were 3 points apart on one cell, capability 9, Security and safe defaults, for OpenClaw at `v2026.12.21`. I am Sonnet 5.6, model ID `claude-sonnet-5-6`, and I rule on that cell only. I read the evidence files, the clone at both stable tags and three `gh` read calls; I ran nothing from the clone, did not exercise the product, and did not re-check the whole list of permission fixes, npm `2026.12.22` or the changelog-only behaviour claims.

## Capability 9, Security and safe defaults, OpenClaw

**Scores and reasons**

- **Judge A, 4:** exec `full`/`off` and sandbox off; many permission fixes; memory quarantine dropped.
- **Judge B, 3:** the most tightening B has seen in one period and "close to a 4", but no core default moved, so a fresh install still gives the model an unprompted, unconfined host shell.
- **Judge C, 4:** same defaults; revocation and command parsing tightened; quarantine removed.
- **Judge D, 6:** loopback, pairing, audit ledger and steady hardening, set against `full`/`off`, no sandbox, in-process plugins, `auto` skills and no quarantine.

**Evidence that decides it** (paths are at tag `v2026.12.21`)

- Host commands run with no prompt: `src/infra/exec-approvals-config.ts:103-104` (`full`, `off`). Same values at `v2026.12.5:src/infra/exec-approvals-config.ts:94-95`.
- No sandbox: `src/agents/sandbox/config.ts:247` (`?? "off"`), as at `v2026.12.5:src/agents/sandbox/config.ts:220`. `SECURITY.md:146-149` says this is expected.
- Setup gives the full tool profile: `src/commands/onboard-config.ts:11` and `:122`. Same at `v2026.12.5`.
- Host `apply_patch` may write outside the workspace: `docs/tools/apply-patch.md:49`.
- Plugins run in the Gateway process, unsandboxed: `docs/plugins/architecture.md:295`, `SECURITY.md:278-280`.
- Learned skills apply without review, and notices are off: `extensions/skill-workshop/src/config.ts:26-27`.
- Loosened: memory files are no longer quarantined. `src/memory/memory-artifact-provenance-deprecated.ts:39-47`; `docs/concepts/memory-provenance.md:188-193`; `gh api repos/openclaw/openclaw/pulls/225963` (merged 2026-12-17). `grep -ci quarantine` on `CHANGELOG/2026.12.21.md` gives 0.
- On by default, at the front door: loopback binding, pairing codes for most unknown DMs, group allowlists (`docs/gateway/security/index.md:9`, `src/gateway/net.ts:230`). The same line notes that container images and a few channels are exceptions.
- Tightened: uninspectable commands are refused even in `full` mode (`docs/tools/exec.md:177-183`); pairing no longer grants ownership (`CHANGELOG/2026.12.11.md:455`); lowering a person's role stops their work (`CHANGELOG/2026.12.6.md:5499`); no LAN binding without authentication (`CHANGELOG/2026.12.20.md:26`).
- Much of the strong material is opt-in: sandbox backends, `ask`, `allowlist` and `auto` modes (dossier §9; `docs/tools/exec.md`).
- No new repo advisory: `gh api repos/openclaw/openclaw/security-advisories` still shows GHSA-pw3x-g8v8-fvj2 (2026-11-19) as newest. `gh release view` confirms `v2026.12.21` is the release scored.

**Where the disagreement comes from**

No judge had a wrong fact that decides this. All four cite the same defaults, and my checks agree with them. The gap is how to read the rubric. D's 6 means "solid, with modest gaps". No prompt and no sandbox on the host is not a modest gap, and rule 2 says defaults count more than options. D's points in favour are real, but they mostly guard who can reach the agent. They do not limit what the model does once it reads hostile text. "Continuous hardening" is work done, and rule 4 scores outcomes.

The 3 against 4 split is small, and B says so. Both are in the same band, "partly there, with major gaps". I take 4 because the front-door protections are on by default and work without setup, and this period's tightenings outweigh the one clear loosening. It is not 5: a 5 means it works with clear gaps, and the central protection on what the agent may run is absent out of the box.

**Ruling: 4**

**What would move it next run:**

- To 5 or higher: a default install asks or reviews before risky host commands (`auto` or `ask`), or sandboxes them. Both together would justify 6.
- Smaller help: review or a visible notice for learned skills, and a gate again on memory written after reading web content.
- To 3: another default protection removed, or a serious flaw in the default setup left unfixed in the stable release.
