package telegram

import "tenant/internal/logs/event"

// Telegram is the relay's event provider (docs/EVENTS.md): the long-poll
// connection, messages in and out, and the approval cards' delivery. Field
// names match the Discord relay's, so the shared relay code logs either by
// name. Message text is personal: a sensitive field, never in a template.
var Telegram = event.NewProvider("telegram", "telegram")

// The long-poll connection: lifecycle (1–999) and its warnings (2000s).
var Connection = Telegram.Event(1, event.Info, "Connection", "Telegram long-poll connection").
	Doc("The relay's long poll of the Telegram Bot API (getUpdates), from the relay starting to it stopping. Failed polls in between are retried inside it; it fails only when Telegram refuses the bot token for good.",
		"Start: the relay was turned on. Stop: it was turned off, its token was swapped, or Tenant stopped. Fail: Telegram answered 401, the bot token is wrong or was revoked.",
		"On a fail, get the token from @BotFather (/token, or /revoke for a new one), configure it again, then turn the relay on again (/telegram on).")

var PollFailed = Telegram.Event(2001, event.Warning, "Connection", "Polling Telegram failed; retrying: {err}", "err").
	Doc("One getUpdates long poll failed, and the relay polls again with backoff. Messages wait at Telegram meanwhile and are not lost.",
		"The host is offline, DNS or a proxy fails, Telegram is down, or it rate-limited the poll.",
		"None when it is rare. If it repeats, check the host's network and that api.telegram.org is reachable from it.")

var TokenInUse = Telegram.Event(2002, event.Warning, "Connection", "Another client is polling this bot token; the relay stopped", "err").
	Doc("Telegram answered 409 Conflict: the bot token is in use elsewhere, so the relay stopped polling rather than fight for the updates.",
		"A second Tenant, a development checkout or another program polls the same bot token, or a webhook is set for the bot (getUpdates and a webhook exclude each other).",
		"Stop the other program, or give it a bot of its own. If a webhook is set, remove it (the Bot API's deleteWebhook). Then turn the relay on again (/telegram on).")

// Messages (1000s) and their warnings (2100s).
var Received = Telegram.Event(1001, event.Info, "Message", "Message {message} from {author} in chat {channel}",
	"message", "channel", "guild", "author", "bytes", "attachments", "text").Sensitive("text").
	Doc("The relay accepted a message from the operator in a private chat with the bot. Guild is always empty on Telegram.",
		"The operator wrote to the bot.",
		"None. Messages from anyone else are ignored (see the stranger event).")

var RelayTurn = Telegram.Event(1002, event.Info, "Relay turn", "Relay turn in chat {channel} (approvals: {approvals})", "channel", "approvals").
	Doc("A turn of the Telegram agent, from the message that started it until its answer is ready. Approvals says where its gated actions ask: the broker (relay.permissions), the approver (buttons) or none.",
		"The operator asked the bot something. A fail is a turn that ended with an error, which the relay also replies in Telegram; a stopped turn is not a fail.",
		"On a fail, read the error and the turns log for the same trace.")

var Delivery = Telegram.Event(1003, event.Info, "Delivery", "Message to chat {channel}", "channel", "bytes").
	Doc("The bot sending one message to a chat: a relay answer, a notice or an approval card.",
		"A fail is a message Telegram did not accept: the operator blocked the bot or never started a chat with it (403), the message is empty or too long, Telegram rate-limited it, or the network failed.",
		"On a fail, check the error: open the chat with the bot and press Start, or check the host's network. The message was not sent and is not retried.")

var Stranger = Telegram.Event(1004, event.Info, "Message", "Ignored a message from {author}, who is not the operator", "author").
	Doc("Someone other than the operator wrote to the bot, and the relay ignored it. It is logged once per sender per hour.",
		"The bot's username is public: anyone can find it and write to it.",
		"None, unless it is you writing from another account: set telegram.operator_id to that account's numeric id.")

var Throttled = Telegram.Event(2101, event.Warning, "Message", "Messages from {author} are coming too fast; told them to slow down", "author", "channel").
	Doc("The relay dropped a message because its sender is over the relay's rate limit (about 6 messages in 30 seconds).",
		"The operator is sending messages faster than the limit: a burst, or a paste Telegram split into many messages.",
		"Wait and send again.")

var RateLimited = Telegram.Event(2102, event.Warning, "Delivery", "Telegram rate-limited {method}; retry after {retry_after}", "method", "retry_after").
	Doc("Telegram refused a request with 429 Too Many Requests. A wait of 30 seconds or less is waited out and the request sent once more; a longer one fails the request.",
		"The bot sent too many requests in a short time: a long answer in many chunks, a burst of approval cards, or another program using the same bot token.",
		"None when it is rare. If it repeats, make sure no other program uses this bot's token.")

var AttachmentFailed = Telegram.Event(2103, event.Warning, "Message", "An attachment could not be downloaded: {err}", "file", "err").Sensitive("file").
	Doc("A file the operator sent could not be saved to the relay inbox; the turn goes ahead without it and the operator is told.",
		"Telegram's getFile or the download failed, the file is over the Bot API's 20 MB download limit, or the inbox folder could not be written.",
		"Send the file again, smaller than 20 MB. If it repeats, check free disk space and the permissions of <data>/relay-inbox.")

// The approval cards' delivery (1200s and 2200s). The decisions themselves
// are the Security log's.
var CardPosted = Telegram.Event(1201, event.Info, "Approval card", "Approval card {message} posted in chat {channel} ({layout})", "message", "channel", "layout", "action").
	Doc("An approval card for a gated action reached Telegram, with Approve and Deny buttons.",
		"A Telegram-driven turn reached an action whose category asks for approval.",
		"Approve or deny it on the card.")

var CardFallback = Telegram.Event(2201, event.Warning, "Approval card", "Approval card fell back to {fallback} in chat {channel}: {err}", "fallback", "channel", "err").
	Doc("Telegram rejected an approval card, so the relay posted it in a simpler form: a text prompt the operator answers with APPROVE-<nonce> or deny.",
		"Telegram did not accept the card's buttons, or could not be reached.",
		"None when it is rare; the prompt still reached the operator. If the text prompt fails too, the action is denied when the card times out.")

var CardNoChannel = Telegram.Event(2202, event.Warning, "Approval card", "Approval for {action} denied: no operator chat to post the card in", "action").
	Doc("A gated action was denied without asking, because the relay had no chat to ask the operator in.",
		"The action came from a Telegram-driven turn after the relay stopped, or the relay is not fully configured.",
		"Turn the relay on (/telegram on) with telegram.operator_id set, and ask again from Telegram.")

var CardEditFailed = Telegram.Event(2203, event.Warning, "Approval card", "Approval card {message} could not be updated to {verdict}: {err}", "message", "verdict", "err").
	Doc("An approval card was resolved, but its message in Telegram still shows live buttons. The verdict applies anyway; a later click only gets a generic reply.",
		"Telegram refused the edit: the message was deleted, is older than 48 hours, or the network failed.",
		"None: the decision stands. Delete the stale card if it confuses.")

var AckFailed = Telegram.Event(2204, event.Warning, "Approval card", "A button click ({click}) could not be acknowledged: {err}", "click", "err").
	Doc("Telegram was not told that a button click was handled, so the button keeps its loading spinner for a while. For a verdict click, the verdict still applies.",
		"answerCallbackQuery failed: the click was older than Telegram allows, the host is busy or the network failed.",
		"None when it is rare. Check the card or the relay's reply to see what was decided.")
