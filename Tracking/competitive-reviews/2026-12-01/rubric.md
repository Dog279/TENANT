# Judging rubric (2026-12-01)

The prompt used on 2026-10-02 and 2026-11-13 was not saved. This file rebuilds it from the judge cards and the
referee notes of 2026-11-13, and adds the three sections marked "new this run". Every judge got this file. Judge D got it without
the "Anchoring" section, so that it saw no earlier scores.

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
   `main` when users install a stable release, counts for less. Say so in the evidence.
2. **Defaults count more than options.** A protection that is off until the user turns it on counts for less than
   one that is on out of the box. The same goes for a capability that needs extra setup.
3. **Delivery is charged to rows 11 and 13.** If people cannot obtain a product or nobody uses it, that lowers
   Install (11) and Docs, community and ecosystem (13). Do not charge it again on the other rows.
4. **Score outcomes, not volume.** A large test count, many workflows or many plugins are inputs. What counts is
   whether releases work, whether bugs fall and whether the feature does its job.
5. **Every score needs its decisive evidence**, one or two sentences per cell, drawn from the evidence reports or
   from your own checks. Mark anything you could not check.
6. **Rival code is read only.** Search and read the clones. Run nothing from them.
7. **Do not look at the other judges' cards for this run.**

## Anchoring (judges A, B and C)

Start each cell from that lens's 2026-11-13 score and move it only where the evidence changed, or where the new
evidence shows the old score was wrong. For the two cells the referee ruled on (Tenant install 4, Hermes
engineering 5), start from the ruling. List every moved cell with was, now and why. Use the same weights as the
2026-11-13 card for that lens.

Judge D is not anchored and sees no earlier scores. All 14 rows carry equal weight.

## What each card contains

1. Who the judge is (model, lens) and what it could and could not check.
2. Spot-checks: the claims that decide scores, checked against code or live endpoints where the judge has tools.
3. The score table: 14 rows, three products, decisive evidence.
4. Changes from the 2026-11-13 card (anchored judges only).
5. Overall: weights, weighted sums written out, and the result to two decimals.
6. **Wins over the rest (new this run).** For each product, the things it does that neither rival does, or does
   clearly better than both. One line each with the evidence and whether the lead comes from a default, an
   option, or something unreleased. Rank Tenant's wins by how much they matter under your lens and say how long
   each is likely to last.
7. **Gaps (new this run).** For every row where Tenant is behind the leader: the gap in points, what exactly is
   missing, and the smallest change that would move the score by one. Then the three highest-leverage gaps.
8. **Where I am least sure (new this run for A, B and C).** The three cells most likely to be wrong, and why.
