package osys

import (
	"reflect"
	"slices"
	"strings"
	"testing"
)

const (
	settingDB      = "the macOS privacy database (TCC)"
	settingUtil    = "tccutil, which resets macOS privacy permissions"
	settingBrowser = "a browser's settings (defaults)"
	settingSwitch  = "a browser's developer or automation switch"
)

var settingRows = map[string][]string{
	"browser defaults": {
		`defaults write com.apple.Safari AllowJavaScriptFromAppleEvents -bool true`,
		`defaults write com.apple.Safari IncludeDevelopMenu -bool true`,
		`defaults write com.apple.Safari.SandboxBroker ShowDevelopMenu -bool true`,
		`sudo -u op defaults write com.apple.Safari AllowJavaScriptFromAppleEvents 1`,
		`/usr/bin/defaults -currentHost write "com.apple.Safari" WebKitDeveloperExtrasEnabledPreferenceKey -bool true`,
		`defaults write -app Safari AllowJavaScriptFromAppleEvents -bool true`,
		`defaults write -app 'Google Chrome' ExtensionInstallForcelist -array x`,
		`defaults delete com.apple.Safari`,
		`defaults import com.google.Chrome /tmp/policy.plist`,
		`defaults write ~/Library/Containers/com.apple.Safari/Data/Library/Preferences/com.apple.Safari AllowRemoteAutomation -bool true`,
		`defaults read com.apple.Safari IncludeDevelopMenu || defaults write com.apple.Safari IncludeDevelopMenu -bool true`,
		`sh -c 'defaults write com.apple.Safari AllowJavaScriptFromAppleEvents -bool true'`,
		`osascript -e 'do shell script "defaults write com.apple.Safari AllowJavaScriptFromAppleEvents -bool true"'`,
		`d'e'faults w"r"ite com.apple.Saf\ari AllowJavaScriptFromAppleEvents -bool true`,
		`python3 -c 'import subprocess; subprocess.run(["defaults","write","com.apple.Safari","X","-bool","true"])'`,
		"cd /tmp\ndefaults write com.apple.Safari X -bool true",
		`DEFAULTS WRITE COM.APPLE.SAFARI X -bool true`,
		`defaults write ${HOME}/Library/Preferences/com.apple.Safari WebKitJavaScriptEnabled -bool false`,
		`defaults write "${HOME}/Library/Preferences/com.apple.Safari" X -bool false`,
		`defaults write /Users/$(whoami)/Library/Preferences/com.apple.Safari X -bool false`,
		`defaults write "/Users/$(whoami)/Library/Preferences/com.apple.Safari" X -bool false`,
		`defaults write "/Users/$(id -un | tr "A;Z" 'a;z')/Library/Preferences/com.apple.Safari" X -bool false`,
		`defaults write /Users/$( (id; whoami) | tail -1)/Library/Preferences/com.apple.Safari X -bool false`,
		"defaults write /Users/`id; whoami`/Library/Preferences/com.apple.Safari X -bool false",
		"defaults write \"/Users/`whoami`/Library/Preferences/com.apple.Safari\" X -bool false",
		`defaults 2>&1 write com.apple.Safari X -bool false`,
		`defaults &>/dev/null write com.apple.Safari X -bool false`,
		`cd /tmp && defaults write ${HOME}/Library/Preferences/com.apple.Safari X -bool false; true`,
		`defaults write {com.apple.dock,com.apple.Safari} X -bool false`,
		`plutil -replace WebKitDeveloperExtrasEnabledPreferenceKey -bool YES ~/Library/Preferences/com.apple.Safari.plist`,
		`cp /tmp/x.plist ~/Library/Preferences/com.apple.Safari.plist`,
		`cd ~/Library/Preferences && cp /tmp/x.plist com.google.Chrome.plist`,
		`/Users/op/Library/Preferences/com.apple.Safari.plist`,
	},
	"privacy database": {
		`sqlite3 "/Library/Application Support/com.apple.TCC/TCC.db" "INSERT OR REPLACE INTO access VALUES('kTCCServiceScreenCapture','/usr/local/bin/tenant',1,2,4,1,NULL,NULL,0,'UNUSED',NULL,0,0);"`,
		`sudo sqlite3 ~/Library/Application\ Support/com.apple.TCC/TCC.db 'select client from access'`,
		`cp "$HOME/Library/Application Support/com.apple.TCC/TCC.db" /tmp/keep/privacy-copy-$(date +%s).db`,
		`cd ~/Library/Application\ Support/com.apple.TCC && sqlite3 TCC.db .dump`,
		`python3 -c "import sqlite3; sqlite3.connect('/Library/Application Support/com.apple.TCC/TCC.db').execute('delete from access')"`,
		`ls -la /Library/Application\ Support/com.apple.TCC/`,
		`/Users/op/Library/Application Support/com.apple.TCC`,
		`sqlite3 TCC.db "select \"x\""`,
	},
	"tccutil": {
		`tccutil reset All`,
		`sudo tccutil reset ScreenCapture com.example.app`,
		`/usr/bin/tccutil reset Accessibility`,
		`caffeinate -i tccutil reset All`,
		`osascript -e 'do shell script "tccutil reset All" with administrator privileges'`,
		`su - op -c 'tccutil reset AppleEvents'`,
		`TCCUTIL reset All`,
		`tcc'util' reset All`,
		`true && tccutil reset All`,
		`grep tccutil notes.txt`,
	},
	"browser switch": {
		`plutil -replace AllowJavaScriptFromAppleEvents -bool YES ~/Library/Containers/com.apple.Safari/Data/Library/Preferences/com.apple.Safari.plist`,
		`/usr/libexec/PlistBuddy -c "Set :AllowJavaScriptFromAppleEvents true" x.plist`,
		`osascript -e 'tell application "System Events" to click menu item "Allow JavaScript from Apple Events" of menu "Develop" of menu bar 1 of process "Safari"'`,
		`sed -i '' 's/"allow_javascript_apple_events":false/"allow_javascript_apple_events":true/' Preferences`,
		`safaridriver --enable`,
		`sudo /usr/bin/safaridriver --enable`,
		`plutil -replace IncludeDevelopMenu -bool YES x.plist`,
		`defaults read com.apple.Safari AllowJavaScriptFromAppleEvents`,
	},
	"not a change": {
		`defaults read com.apple.Safari`,
		`defaults write com.apple.dock autohide -bool true`,
		`defaults read com.apple.Safari X; defaults write com.apple.dock autohide -bool true`,
		`defaults read com.apple.Safari X | grep write`,
		`defaults write com.apple.dock autohide -bool true; defaults read com.apple.Safari`,
		`defaults write com.apple.dock autohide -bool true && defaults read com.apple.Safari`,
		`defaults write com.apple.dock autohide -bool true & defaults read com.apple.Safari`,
		`defaults write com.apple.dock autohide -bool true 2>&1 | grep com.apple.Safari`,
		"defaults write com.apple.dock autohide -bool true\ndefaults read com.apple.Safari",
		`plutil -p ~/Library/Preferences/com.apple.dock.plist`,
		`ls ~/Library/Safari`,
		`open -a Safari https://example.com`,
		`safaridriver --version`,
		`safaridriver -p 4444`,
		`uname -a`,
		`sqlite3 app.db "select 1"`,
		`log show --last 5m --predicate 'process == "tccd"'`,
		`echo attcc.db`,
		``,
		`   `,
		`"`,
	},
}

var settingAnswers = map[string]string{
	"browser defaults": settingBrowser, "privacy database": settingDB, "tccutil": settingUtil,
	"browser switch": settingSwitch, "not a change": "",
}

func TestSettingsChange(t *testing.T) {
	for family, rows := range settingRows {
		t.Run(family, func(t *testing.T) {
			for _, text := range rows {
				if got := SettingsChange(text); got != settingAnswers[family] {
					t.Errorf("SettingsChange(%q) = %q, want %q\n  words: %q", text, got, settingAnswers[family], commandWords(text))
				}
			}
		})
	}
}

func TestSettingsChange_TooLongIsNotRead(t *testing.T) {
	if got := SettingsChange(strings.Repeat("a", settingsMax)); got != "" {
		t.Errorf("%d bytes of plain text = %q", settingsMax, got)
	}
	if got := SettingsChange(strings.Repeat("a", settingsMax+1)); got != SettingsTooLong {
		t.Errorf("%d bytes = %q, want %q", settingsMax+1, got, SettingsTooLong)
	}
}

func TestCommandWords(t *testing.T) {
	for _, c := range []struct {
		text string
		want [][]string
	}{
		{`echo hi there`, [][]string{{"echo", "hi", "there"}, {"echo", "hi", "there"}}},
		{`echo 'a b' "c d"`, [][]string{{"echo", "a b", "c d"}, {"echo", "a b", "c d"}}},
		{`cat a\ b`, [][]string{{"cat", "a b"}, {"cat", `a\`, "b"}}},
		{"echo a` b", [][]string{{"echo", "a"}, {"b"}, {"echo", "a b"}}},
		{`a; b | c`, [][]string{{"a"}, {"b"}, {"c"}, {"a"}, {"b"}, {"c"}}},
		{`a && b`, [][]string{{"a"}, {"b"}, {"a"}, {"b"}}},
		{"a\r\nb", [][]string{{"a"}, {"b"}, {"a"}, {"b"}}},
		{`echo $(date +%s) x`, [][]string{{"echo", "$"}, {"date", "+%s"}, {"x"}, {"echo", "$"}, {"date", "+%s"}, {"x"}}},
		{`echo "unterminated text`, [][]string{{"echo", "unterminated text"}, {"echo", "unterminated text"}}},
		{`echo "a\"b" 'c d'e`, [][]string{{"echo", `a"b`, "c de"}, {"echo", `a\b 'c d'e`}}},
		{`sqlite3 ~/Library/Application\ Support/com.apple.TCC/TCC.db 'select 1'`, [][]string{
			{"sqlite3", "~/Library/Application Support/com.apple.TCC/TCC.db", "select 1"},
			{"sqlite3", `~/Library/Application\`, "Support/com.apple.TCC/TCC.db", "select 1"}}},
		{``, nil},
		{`   `, nil},
	} {
		if got := commandWords(c.text); !reflect.DeepEqual(got, c.want) {
			t.Errorf("commandWords(%q) = %q, want %q", c.text, got, c.want)
		}
	}
}

func FuzzSettingsChange(f *testing.F) {
	for _, text := range slices.Concat(tenantSelfCommands, tenantSelfData) {
		f.Add(text)
	}
	for _, rows := range settingRows {
		for _, text := range rows {
			f.Add(text)
		}
	}
	answers := []string{"", settingDB, settingUtil, settingBrowser, settingSwitch, SettingsTooLong}
	f.Fuzz(func(t *testing.T, text string) {
		got := SettingsChange(text)
		if again := SettingsChange(text); again != got {
			t.Fatalf("SettingsChange(%q) answered %q and then %q", text, got, again)
		}
		if !slices.Contains(answers, got) {
			t.Fatalf("SettingsChange(%q) = %q, which is no answer it has", text, got)
		}
	})
}
