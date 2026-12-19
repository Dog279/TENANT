package imessage

func sendToChatScript(chatGUID, text string) (script string, argv []string) {
	script = `on run argv
	set chatId to item 1 of argv
	set msg to item 2 of argv
	tell application "Messages"
		set targetChat to a reference to chat id chatId
		send msg to targetChat
	end tell
end run`
	return script, []string{chatGUID, text}
}

func sendToBuddyScript(address, text string) (script string, argv []string) {
	script = `on run argv
	set addr to item 1 of argv
	set msg to item 2 of argv
	tell application "Messages"
		set targetService to 1st account whose service type = iMessage
		set targetBuddy to participant addr of targetService
		send msg to targetBuddy
	end tell
end run`
	return script, []string{address, text}
}
