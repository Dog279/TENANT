package main

import "testing"

func TestScriptToolsKeys(t *testing.T) {
	on, off := true, false
	cases := []struct {
		name string
		lc   *launchConfig
		p    *providerConfig
		want bool
	}{
		{"no config", nil, nil, false},
		{"default", &launchConfig{}, &providerConfig{}, false},
		{"install on", &launchConfig{ScriptTools: true}, &providerConfig{}, true},
		{"install on, provider off", &launchConfig{ScriptTools: true}, &providerConfig{ScriptTools: &off}, false},
		{"provider on", &launchConfig{}, &providerConfig{ScriptTools: &on}, true},
	}
	for _, c := range cases {
		if got := scriptToolsOn(c.lc, c.p); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
	c := &commonFlags{backend: "echo", lc: &launchConfig{ScriptTools: true}}
	gen, _, err := genProfiles(c)
	if err != nil {
		t.Fatal(err)
	}
	if len(gen) == 0 {
		t.Fatal("no profiles built")
	}
	for _, p := range gen {
		if !p.ScriptTools {
			t.Fatalf("profile %s did not get script_tools from config.json", p.ID)
		}
	}
}
