# Judging rubric (2026-12-27)

This is the 2026-12-08 rubric. The scale, the 14 capabilities and the rules are unchanged. Four things differ:
the anchor is now each lens's 2026-12-08 card; Tenant is again scored at its stable release under rule 1, with
no special case (on 2026-12-08 its `main` was scored as the release, at the owner's request); rule 7 is spelled
out in full; and the organiser's audit note was finished before any judge started. Every judge got this file.
Judge D got it without the "Anchoring" section, so that it saw no earlier scores.

## What is scored

Three products, each 1 to 10 on the same 14 capabilities. Whole numbers only.

| # | Capability |
|---|---|
| 1 | Messaging channels and surfaces |
| 2 | Tool execution (shell, files, code, background processes) |
| 3 | Browser and computer use |
| 4 | Memory and personalization |
| 5 | Extensibility (skills, plugins, MCP) |
| 6 | Autonomy and scheduling |
| 7 | Multi-agent and delegation (managing other machines counts here) |
| 8 | Model flexibility and local LLMs |
| 9 | Security and safe defaults |
| 10 | Observability and operations |
| 11 | Install, setup UX and cross-platform |
| 12 | Engineering quality and reliability |
| 13 | Docs, community and ecosystem |
| 14 | Self-improvement loop |

## The scale

| Score | Meaning |
|---|---|
| 1–2 | Absent, or present in name only |
| 3–4 | Partly there, with major gaps |
| 5 | It works, but with clear gaps against the leaders |
| 6–7 | Solid, with modest gaps |
| 8 | Strong, close to the best of the three |
| 9 | Leader class |
| 10 | Best in class with no material gap |

## Rules

1. **Score what a user can get and run today.** A feature that only exists on an unreleased branch, or only on
   `main` when users install a stable release, counts for less. The same goes for a feature that is only in a
   published pre-release (alpha, beta, release candidate, canary) when the default install gives the stable
   release: it counts for more than code that is only on `main`, and for less than the same feature in the
   stable release. Say in the evidence which of the three it is.
2. **Defaults count more than options.** A protection that is off until the user turns it on counts for less than
   one that is on out of the box. The same goes for a capability that needs extra setup.
3. **Delivery is charged to rows 11 and 13.** If people cannot obtain a product or nobody uses it, that lowers
   Install (11) and Docs, community and ecosystem (13). Do not charge it again on the other rows.
4. **Score outcomes, not volume.** A large test count, many workflows or many plugins are inputs. What counts is
   whether releases work, whether bugs fall and whether the feature does its job.
5. **Every score needs its decisive evidence**, one or two sentences per cell, drawn from the evidence reports or
   from your own checks. Mark anything you could not check.
6. **Rival code is read only.** Search and read the clones. Run nothing from them.
7. **You judge alone.** Do not look for, open or ask about another judge's card, from this run or from any
   earlier one. The only earlier card an anchored judge may read is the one it was handed as its anchor. Do not
   read the summaries of earlier reviews: they hold every judge's scores. The copies of Tenant's code that the
   judges read have the earlier reviews taken out; do not fetch them from GitHub or anywhere else. The organiser
   does not score and holds no view on what a score should be: nothing in the audit note is a hint.

## How rule 1 applies on this run

All three products are scored at the stable release a default install gives on 2026-12-27:

| Product | Stable release (what is scored) | Also available |
|---|---|---|
| Tenant | `v0.4.2` (2026-12-10) | Pre-releases `v0.4.3-rc.1` to `rc.5`; `main` is the same commit as `v0.4.3-rc.5` |
| OpenClaw | `v2026.12.21` (2026-12-25) | Betas up to `v2026.12.24-beta.1`; `main` |
| Hermes Agent | `v1.1.1` (2026-12-24) | Daily canary builds; `main` |

A feature that is only in a pre-release counts for more than one that is only on `main`, and for less than the
same feature in the stable release. This holds for all three products alike. On 2026-12-08 Tenant's `main` was
scored as if it were the release, because the owner was cutting it that day; that release came out as `v0.4.2`
two days later. So what the 2026-12-08 cards credited to Tenant in full is, with few exceptions the Tenant
report lists, in the stable release now, and what Tenant has added since is in release candidates only.

## Anchoring (judges A, B and C)

Start each cell from that lens's 2026-12-08 score and move it only where the evidence changed, or where the new
evidence shows the old score was wrong. No score went to the referee on 2026-12-08, so every cell starts from the
card. List every moved cell with was, now and why. Use the same weights as the 2026-12-08 card for that lens.

Judge D is not anchored and sees no earlier scores. All 14 rows carry equal weight.

## What each card contains

1. Who the judge is (model, lens) and what it could and could not check.
2. Spot-checks: the claims that decide scores, checked against code or live endpoints where the judge has tools.
3. The score table: 14 rows, three products, decisive evidence.
4. Changes from the 2026-12-08 card (anchored judges only).
5. Overall: weights, weighted sums written out, and the result to two decimals.
6. **Wins over the rest.** For each product, the things it does that neither rival does, or does clearly better
   than both. One line each with the evidence and whether the lead comes from a default, an option, or something
   unreleased. Rank Tenant's wins by how much they matter under your lens and say how long each is likely to last.
7. **Gaps.** For every row where Tenant is behind the leader: the gap in points, what exactly is missing, and the
   smallest change that would move the score by one. Then the three highest-leverage gaps.
8. **Where I am least sure.** The three cells most likely to be wrong, and why.
