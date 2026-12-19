package gsuite

const (
	scopeGmailRead = "https://www.googleapis.com/auth/gmail.readonly"
	scopeGmailMod  = "https://www.googleapis.com/auth/gmail.modify"
	scopeGmailSend = "https://www.googleapis.com/auth/gmail.send"

	scopeCalRead = "https://www.googleapis.com/auth/calendar.readonly"
	scopeCalFull = "https://www.googleapis.com/auth/calendar"

	scopeDriveRead = "https://www.googleapis.com/auth/drive.readonly"
	scopeDriveFull = "https://www.googleapis.com/auth/drive"
)

func scopesFor(allowSend bool) []string {
	if allowSend {
		return []string{scopeGmailMod, scopeGmailSend, scopeCalFull, scopeDriveFull}
	}
	return []string{scopeGmailRead, scopeCalRead, scopeDriveRead}
}

func ScopesFor(allowSend bool) []string { return scopesFor(allowSend) }
