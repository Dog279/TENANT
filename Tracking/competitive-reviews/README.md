# Competitive reviews

A dated history of how Tenant compares with the leading self-hosted agents. Each review folder holds the
evidence reports, each judge's scorecard and a summary. Scores are 1–10 per capability, averaged across judges.

| Date | Tenant | OpenClaw | Hermes Agent | Summary |
|---|---|---|---|---|
| 2026-10-02 | 5.7 | 7.5 | 7.1 | [review](2026-10-02/README.md) |
| 2026-11-13 | 6.2 | 7.5 | 7.2 | [review](2026-11-13/README.md) |
| 2026-12-01 | 6.4 | 7.5 | 7.3 | [review](2026-12-01/README.md) |
| 2026-12-08 | 6.5 | 7.5 | 7.2 | [review](2026-12-08/README.md) |
| 2026-12-27 | 6.4 | 7.6 | 7.2 | [review](2026-12-27/README.md) |

The tracked figure is the average of judges A, B and C, each using its own weights, after any referee rulings.

From 2026-11-13 a fourth judge, a different model with equal weights, also scores each run. It is kept out of the
tracked figure so the history stays like for like.

| Date | Judge D: Tenant | OpenClaw | Hermes Agent |
|---|---|---|---|
| 2026-11-13 | 5.9 | 8.2 | 8.1 |
| 2026-12-01 | 5.9 | 8.0 | 7.8 |
| 2026-12-08 | 6.4 | 7.9 | 7.3 |
| 2026-12-27 | 6.3 | 8.4 | 7.8 |

From 2026-12-01 each judge is a different model (Opus, Fable, Codex and DeepSeek), and the rubric the judges
follow is kept in the review folder.

On 2026-12-08 three things differ from the run before, so read that row with care. Tenant's `main` was scored as
the release, because the owner was cutting it that day. Judge C ran on Claude Sonnet 5.5, anchored to the Codex
card, because Codex could not sign in. Judge D could open the code for the first time, running inside Tenant.

On 2026-12-27 every product is again scored at its stable release, so Tenant is `v0.4.2` and its release
candidates count for less; compare that row with 2026-12-01 more than with 2026-12-08. One score went to the
referee (OpenClaw's security, ruled 4), and the tracked figure uses the ruling. Three judges changed model:
A is Claude Opus 5.6, C is Codex again, and D is Mistral 5 Flash on the DGX ring, so Judge D's row is a
different model from the three above it. The organiser does not score, and each judge worked in its own space.
