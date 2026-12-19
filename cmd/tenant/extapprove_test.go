package main

import "testing"

func TestParseExtButtonID(t *testing.T) {
	valid := []struct {
		custom  string
		verdict string
		ns, id  string
	}{
		{"ext-approve:qi:QI-1", "approve", "qi", "QI-1"},
		{"ext-deny:qi:QI-12", "deny", "qi", "QI-12"},
		{"ext-approve:deploy-bot:release_42", "approve", "deploy-bot", "release_42"},
		{"ext-approve:a:B.2", "approve", "a", "B.2"},
	}
	for _, tc := range valid {
		verdict, ns, id, ok := parseExtButtonID(tc.custom)
		if !ok || verdict != tc.verdict || ns != tc.ns || id != tc.id {
			t.Errorf("parseExtButtonID(%q) = (%q,%q,%q,%v), want (%q,%q,%q,true)",
				tc.custom, verdict, ns, id, ok, tc.verdict, tc.ns, tc.id)
		}
	}

	invalid := []string{
		"",
		"approve:nonce",
		"qi-approve:QI-1",
		"ext-approve:qi",
		"ext-approve::QI-1",
		"ext-approve:qi:",
		"ext-approve:QI:QI-1",
		"ext-approve:qi:../escape",
		"ext-approve:../..:x",
		"ext-approve:qi:a\\b",
		"ext-approve:qi:a/b",
		"ext-approve:qi:" + string(make([]byte, 70)),
		"ext-nope:qi:QI-1",
	}
	for _, custom := range invalid {
		if _, _, _, ok := parseExtButtonID(custom); ok {
			t.Errorf("parseExtButtonID(%q) accepted, want rejected", custom)
		}
	}
}
