package desktop

import (
	"tenant/internal/logs/event"
	"tenant/internal/pluginreg"
)

var Events = pluginreg.NewEvents("desktop", "Screen")

var (
	Looked = Events.Provider.Event(1101, event.Info, "Look", "picture {picture} of the screen taken: {width} by {height}", "picture", "width", "height", "display", "tool").
		Doc("The agent took a picture of the screen, or of part of it, and the model was given it.",
			"The model called desktop_look or desktop_zoom and the operator approved it, or allowed it beforehand (the computer permission, or one scheduled job's Use the computer).",
			"Nothing to do; this is the record of what the model was shown and when. The picture is saved with the conversation's other images.")

	Acted = Events.Provider.Event(1102, event.Info, "Act", "{tool} sent: {what}", "tool", "what").
		Doc("The agent clicked, dragged, scrolled, typed or pressed a key on this computer.",
			"The model called the tool and the operator approved that one action, or allowed it beforehand (the computer permission, or one scheduled job's Use the computer).",
			"Nothing to do. Typed text is recorded as a count of characters, never as the text.")

	Switched = Events.Provider.Event(1103, event.Info, "Switch", "computer use switched {state} on this machine, {by}", "state", "by").
			Doc("The machine's switch for computer use was turned on or off. With it on, the agent may be shown the screen and may click and type, after approval or as the computer permission allows; with it off the screen tools do not run at all.",
			"The operator used /computer or the dashboard's switch on a master, or `tenant child desktop` on a fleet machine.",
			"Nothing to do if that was you. If it was not, switch it off and find out who has the terminal, the dashboard or the machine.")

	AccessAsked = Events.Provider.Event(1104, event.Info, "Access", "macOS was asked to show its request for {what}, by {by}", "what", "by").
			Doc("Tenant had macOS put its own request on this Mac's screen, for Screen & System Audio Recording (screen) or for Accessibility (input), and opened System Settings at that list.",
			"The operator ran `tenant child install`, `tenant child desktop enable` or `tenant child desktop access` on this Mac, or, on its master, switched computer use on or pressed Ask on its screen on the machine's page of the dashboard.",
			"Switch Tenant on in the list System Settings shows. If Tenant is not in it, add it with +. Nothing is allowed until a person at the Mac does so.")

	AccessChanged = Events.Provider.Event(1105, event.Info, "Access", "macOS now lets Tenant see the screen: {screen}; click and type: {input}", "screen", "input").
			Doc("What macOS allows Tenant on this Mac changed since Tenant last looked: seeing the screen, and clicking and typing, each on or off.",
			"A person at the Mac switched Tenant on or off in System Settings, a management profile did, or an update replaced the binary: macOS ties both permissions to the exact binary until Tenant is signed with a Developer ID.",
			"Nothing to do if that was meant. If it went off after an update, take Tenant out of both lists and ask again: `tenant child desktop access` on the Mac, or Ask on its screen on the master.")

	AccessNotAsked = Events.Provider.Event(2106, event.Warning, "Access", "macOS's permissions for Tenant could not be read or asked for: {why}", "why").
			Doc("Tenant could not read what macOS allows it on this Mac, or a request to have macOS show its permission request did not go through or went only part of the way.",
			"Nobody is logged in at the Mac's screen, the helper script failed or ran out of time, System Settings did not open, or the child's audit log could not take the record of the request.",
			"Read why. Log in at the Mac and ask again. If System Settings did not open, open Privacy & Security there by hand.")

	SwitchedOff = Events.Provider.Event(2105, event.Warning, "Refusal", "{tool} refused: computer use is switched off on this machine", "tool").
			Doc("A screen tool was called while the machine's switch for computer use was off. Nothing ran and nobody was asked.",
			"The tools were enabled some other way (the Tools page, a fleet call) or the model called one from memory.",
			"Nothing to do. To let the agent work the screen, switch computer use on: /computer enable, the dashboard, or `tenant child desktop enable` on a fleet machine.")

	NotPresent = Events.Provider.Event(2101, event.Warning, "Refusal", "{tool} refused: the request did not come from the terminal app, a signed-in dashboard or a scheduled job that may use the computer", "tool").
			Doc("A screen tool was refused before anyone was asked, because the turn came from a chat relay, a scheduled job that was not given Use the computer, a script with the API key, or a program that starts turns of its own.",
			"A message over Discord or iMessage, a scheduled job without Use the computer among its own settings, a request made with the dashboard's API key, or a turn neither the terminal app nor a signed-in dashboard started (an eval, an MCP client driving Tenant) led the model to call a screen tool. Nobody is behind those to answer for what a click would do.",
			"Nothing to do if that was not meant. To work the screen, ask from the terminal app, or from the dashboard in a signed-in browser. To let one scheduled job work it, set Use the computer to Allow for that job on the Scheduled jobs page.")

	Guarded = Events.Provider.Event(2102, event.Warning, "Refusal", "{tool} refused: {reason}", "tool", "reason").
		Doc("A screen action was refused, before anyone was asked, because of the program it was aimed at: a terminal, a script editor, a code editor or another place on the list that runs what is typed, such as the Run dialog and Task Scheduler on Windows (keys, text and anything that could paste), or Tenant's own dashboard (everything).",
			"What is typed into a terminal runs as a command, past the rules os_exec answers to; and the dashboard's buttons answer Tenant's own requests and change its permissions.",
			"Nothing to do. To run a command, the agent uses os_exec. If the dashboard was in the way, keep it in a window of its own.")

	ChordRefused = Events.Provider.Event(2103, event.Warning, "Refusal", "the key combination {keys} was refused: Tenant never sends it", "keys").
			Doc("The model asked for a key combination Tenant never sends: one that locks the screen, logs out, force quits or switches console, or on Windows opens the Run dialog.",
			"The model chose it, by mistake or because something on the screen told it to.",
			"Nothing to do. If it follows text the agent read on the screen, treat that page or document as hostile.")

	OtherWaiting = Events.Provider.Event(2104, event.Warning, "Refusal", "{tool} was approved and not sent: another request was waiting for an answer", "tool").
			Doc("The operator approved a screen action while another request for approval was still open, and the action was not sent.",
			"The model asked for two things at once. The other request's Approve button may be on the screen, and a click could have pressed it.",
			"Nothing to do: the model is told to ask for one screen action at a time. Answer the other request; the agent asks again.")

	NoAccess = Events.Provider.Event(3101, event.Error, "Access", "{tool} could not run: {err}", "tool", "err").
			Doc("A screen tool failed because the operating system has not allowed Tenant to read the screen or to send clicks and keys.",
			"On macOS the program Tenant was started from (the terminal app, or Tenant itself as a service) is not switched on under Screen & System Audio Recording or under Accessibility. "+
				"On Windows Tenant runs as a service in session 0, which has no screen; the screen is locked or showing a sign-in or administrator prompt; or the program aimed at runs as administrator and Tenant does not.",
			"On macOS switch it on in System Settings, Privacy & Security, then quit that program and start it again; `tenant doctor` shows which of the two is missing. "+
				"On a fleet Mac the child is the program: `tenant child desktop access` there, or Ask on its screen on the master, has macOS ask. "+
				"On Windows run Tenant in the signed-in person's session (the terminal app, or `tenant service install` without --system), unlock the screen or answer the prompt, or leave that program to the operator.")

	Failed = Events.Provider.Event(3102, event.Error, "Driver", "{tool} failed: {err}", "tool", "err").
		Doc("A screen tool failed in the operating system's own screenshot or event programs.",
			"The display went away, the session is locked, the screenshot is too large to hand to a model, or the operating system changed something Tenant relies on.",
			"Read the error. Unlock the session and try again; if it persists on an unlocked desktop, report it with the error text.")
)
