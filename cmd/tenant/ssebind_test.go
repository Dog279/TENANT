package main

import (
	"strings"
	"testing"
)

func TestCheckSSEBindPolicy(t *testing.T) {
	cases := []struct {
		addr        string
		insecureLAN bool
		wantErr     bool
	}{
		{"", false, false},
		{"127.0.0.1:8765", false, false},
		{"localhost:8765", false, false},
		{"[::1]:8765", false, false},
		{"0.0.0.0:8765", false, true},
		{":8765", false, true},
		{"192.168.1.10:8765", false, true},
		{"192.168.1.10:8765", true, false},
		{"0.0.0.0:8765", true, false},
	}
	for _, tc := range cases {
		err := checkSSEBindPolicy(tc.addr, tc.insecureLAN)
		if tc.wantErr && err == nil {
			t.Errorf("checkSSEBindPolicy(%q, insecureLAN=%v) = nil, want refusal", tc.addr, tc.insecureLAN)
		}
		if !tc.wantErr && err != nil {
			t.Errorf("checkSSEBindPolicy(%q, insecureLAN=%v) = %v, want ok", tc.addr, tc.insecureLAN, err)
		}
		if tc.wantErr && err != nil && !strings.Contains(err.Error(), "insecure-lan") {
			t.Errorf("refusal for %q should name the --insecure-lan flag; got %q", tc.addr, err.Error())
		}
	}
}
