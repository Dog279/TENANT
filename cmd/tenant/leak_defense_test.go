package main

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestSafeDisplayEndpoint_RedactsNonURL(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{"valid https", "https://api.z.ai/api/coding/paas/v4", "https://api.z.ai/api/coding/paas/v4"},
		{"valid http localhost", "http://localhost:11434", "http://localhost:11434"},
		{"empty", "", "(unset)"},
		{"whitespace", "   ", "(unset)"},
		{"api key shape", "0123456789abcdef0123456789abcdef.FAKEfakeFAKEfake", "[redacted — non-URL endpoint, see `tenant doctor`]"},
		{"sk-prefix", "sk-abc123def456", "[redacted — non-URL endpoint, see `tenant doctor`]"},
		{"bare hostname", "api.z.ai", "[redacted — non-URL endpoint, see `tenant doctor`]"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := safeDisplayEndpoint(c.in)
			if got != c.want {
				t.Errorf("safeDisplayEndpoint(%q) = %q, want %q", c.in, got, c.want)
			}
		})
	}
}

func TestSafeDisplayEndpoint_NeverLeaksSecret(t *testing.T) {
	for _, secret := range []string{
		"sk-AbCdEf1234567890ZzYyXxWwVvUu",
		"0123456789abcdef0123456789abcdef.FAKEfakeFAKEfake",
		"ghp_VeryLongGitHubPersonalAccessTokenStyleString12345",
	} {
		got := safeDisplayEndpoint(secret)
		if strings.Contains(got, secret) {
			t.Errorf("safeDisplayEndpoint LEAKED %q in output %q", secret, got)
		}
		for i := 0; i+6 <= len(secret); i++ {
			chunk := secret[i : i+6]
			if strings.Contains(got, chunk) {
				t.Errorf("safeDisplayEndpoint leaked 6-char substring %q from input; output: %q", chunk, got)
			}
		}
	}
}

func TestSanitizeEndpoints_BlankBadEndpoint(t *testing.T) {
	lc := &launchConfig{
		Providers: map[string]*providerConfig{
			"good": {Kind: "vllm", Endpoint: "http://localhost:8000"},
			"leaked-key": {
				Kind:     "zai",
				Endpoint: "0123456789abcdef0123456789abcdef.FAKEfakeFAKEfake",
			},
			"orphaned": {
				Kind:     "totally-unknown",
				Endpoint: "sk-some-key",
			},
		},
	}
	lc.SanitizeEndpoints()
	if lc.Providers["good"].Endpoint != "http://localhost:8000" {
		t.Errorf("good endpoint mutated: %q", lc.Providers["good"].Endpoint)
	}
	leaked := lc.Providers["leaked-key"].Endpoint
	if leaked == "0123456789abcdef0123456789abcdef.FAKEfakeFAKEfake" {
		t.Error("leaked-key endpoint NOT sanitized — secret still in config")
	}
	if !strings.Contains(leaked, "api.z.ai") {
		t.Errorf("leaked-key endpoint should have been replaced with zai catalog default; got %q", leaked)
	}
	if lc.Providers["orphaned"].Endpoint != "" {
		t.Errorf("orphaned endpoint (unknown kind) should be blanked, not replaced; got %q", lc.Providers["orphaned"].Endpoint)
	}
}

func TestLoadLaunchConfig_SanitizesOnLoad(t *testing.T) {
	dir := t.TempDir()
	bad := &launchConfig{
		Provider: "zai",
		Providers: map[string]*providerConfig{
			"zai": {
				Kind:     "vllm",
				Endpoint: "0123456789abcdef0123456789abcdef.FAKEfakeFAKEfake",
			},
		},
	}
	if err := bad.Save(dir); err != nil {
		t.Fatal(err)
	}
	loaded, err := loadLaunchConfig(dir)
	if err != nil {
		t.Fatal(err)
	}
	got := loaded.Providers["zai"].Endpoint
	if strings.Contains(got, "3b8ff1a652474e9ca3c38c71582a47c6") {
		t.Errorf("loadLaunchConfig should sanitize bad endpoint on load; got %q", got)
	}
}

func TestModelInfos_UsesSafeEndpoint(t *testing.T) {
	lc := &launchConfig{
		Provider: "leaked",
		Providers: map[string]*providerConfig{
			"leaked": {Kind: "vllm", Endpoint: "sk-veryverysecretAPIkey1234567890"},
			"good":   {Kind: "vllm", Endpoint: "http://localhost:8000"},
		},
	}
	infos := modelInfos(lc, nil)
	for _, mi := range infos {
		if strings.Contains(mi.Endpoint, "sk-veryverysecret") {
			t.Errorf("modelInfos leaked secret in endpoint for %q: %q", mi.Name, mi.Endpoint)
		}
		if mi.Name == "good" && mi.Endpoint != "http://localhost:8000" {
			t.Errorf("modelInfos mangled valid endpoint: %q", mi.Endpoint)
		}
	}
}

func TestEndToEnd_NoSecretLeaksThroughDisplay(t *testing.T) {
	dir := t.TempDir()
	secret := "sk-EndToEndLeakCanaryToken_DoNotEcho_123456"
	bad := &launchConfig{
		Provider:  "zai",
		Providers: map[string]*providerConfig{"zai": {Kind: "vllm", Endpoint: secret}},
	}
	_ = bad.Save(dir)
	loaded, err := loadLaunchConfig(filepath.Clean(dir))
	if err != nil {
		t.Fatal(err)
	}
	infos := modelInfos(loaded, nil)
	for _, mi := range infos {
		if strings.Contains(mi.Endpoint, secret) {
			t.Errorf("END-TO-END LEAK: secret survived loadLaunchConfig + modelInfos in field Endpoint=%q", mi.Endpoint)
		}
		if strings.Contains(mi.Endpoint, secret[:10]) {
			t.Errorf("END-TO-END PARTIAL LEAK: 10-char prefix of secret reached display in %q", mi.Endpoint)
		}
	}
}
