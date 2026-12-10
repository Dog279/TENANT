# Computer use on a real desktop: a look and an action the operator denies

**Date:** 2026-12-09
**Ticket:** TEN-625, the first of its five lines
**Verdict:** passed, with one display fault found (TEN-644)

This is the record of one run on one computer. It covers the path the unit tests could not:
a person signed in to the dashboard says no to a screen request, on a desktop that is in use.

## The machine

| | |
|---|---|
| Computer | the development computer: a physical machine with one display, its owner signed in and working in other programs during the run |
| System | Windows 11 Enterprise, version 10.0.26300.10248 |
| Tenant | a build of commit `f108d25` (branch `fix/stability-batch-2`), started as `tenant serve` in the owner's session, not as a service, with a config folder and a data folder of its own |
| Model | `glm-5.3-flash` on a vLLM server on the local network |
| Operator | a headless Chromium on the same computer, signed in to the dashboard at `127.0.0.1` with the sign-in key |

Everything the operator did was done in that signed-in browser: turning computer use on, sending
the two messages, and pressing **Deny**. The API key was used only to wait for the turn and to
read the list of requests, and for the last check below.

## What was done, and what was found

| # | Step | Found |
|---|---|---|
| 1 | **Approvals & safety**: Computer use, **Turn on**, **Yes, turn on**. | The page says "on". `config.json` has `desktop: true`. The `plugin.desktop` log has "computer use switched on on this machine, from the dashboard", and the Security log has the change to `config.json`. **Use the computer** is on Ask. |
| 2 | Chat: asked for one `desktop_look` of display 1. | One request waits, in category `computer`: "take a picture of display 1 and give it to the model". |
| 3 | **Deny** on the Approvals page. | The tool answers "blocked: this wasn't approved (denied, timed out, or refused by a safety setting). This is a safety boundary, not a bug", and the agent says so and stops. No picture is saved under `attachments/`. The `plugin.desktop` log has no line for a look. |
| 4 | Character Map was started minimized, as a window nobody else would touch. Chat: asked for one `desktop_front` on it. | One request waits: "restore Character Map (window "Character Map") and bring it to the front, then a picture of display 1 to the model (the agent says: …)". |
| 5 | **Deny**. | The same answer to the agent. Character Map is still minimized. The program in front is the one that was in front before, and the pointer is where it was (1244,719 before and after). No picture is saved, and the `plugin.desktop` log has no line for an action. |
| 6 | The Security log. | For each of the two: "Approval requested" (`security/4101`, actor `agent`, surface `local`) and "Approval denied" (`security/4103`, actor `operator`, surface `dashboard`), with the card's text. |
| 7 | The first message again, sent by a script with the API key and no sign-in. | No request is filed and nobody is asked. The tool answers that the screen tools run only for the terminal app or a signed-in dashboard, and the `plugin.desktop` log has "desktop_look refused: the request did not come from the terminal app or a signed-in dashboard" (`plugin.desktop/2101`). |

## The fault found

After the turn, a fresh load of the Chat page shows the denied call with a green **ok**, while
the `turns` log records it as failed. The page draws earlier calls from the stored conversation,
which does not keep whether a call ended in an error (TEN-644). The answer under the label is the
right one. The card as it is drawn while the turn runs was not watched.

One thing to know when reading the Security log: the first change made on **Approvals & safety**
writes `settings.main.json` for the first time, and that is recorded as 102 changed settings, one
for each tool's own switch.

## What this run does not show

- **An approved look or action.** Nothing was approved, on purpose: a look sends the whole screen
  to the model, and this desktop was in use.
- **A denied click, key or typed text.** Those need a picture first, so the action denied here
  was the one that needs none, `desktop_front`. Every tool asks in the same place in the code,
  before anything is sent to the screen; this run shows it for two of the eight tools.
- **The terminal app's card.** The operator answered in the dashboard only.
- **More than one display, a locked screen, a program that runs as administrator.**
- The pointer and the program in front were read before and after, about 30 seconds apart, on a
  desktop its owner was using. Character Map staying minimized is the firmer sign.

## The other four lines of TEN-625

None of them was run.

| Line | Why not |
|---|---|
| `/computer --fleet` and the screen tools through `fleet_call`, against a second machine | It needs a second Windows or macOS computer with someone signed in. The Windows test server's address now answers with another SSH host key, so it was not connected to, and the two Linux test machines have no screen tools. |
| A fleet child installed as the machine's service, starting the screen programs in the signed-in user's session | That path is macOS only. On Windows a service child runs in session 0 and its tools answer that it has no screen. |
| The exit path of a background job on a macOS host | Needs a Mac. |
| macOS process protection | Needs a Mac. |
