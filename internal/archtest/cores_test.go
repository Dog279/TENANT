package archtest

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// Every verified core keeps to the convention, nothing else makes its
// decision, and the Proofs job reads each one (docs/VERIFIED-CORES.md).
func TestVerifiedCores(t *testing.T) {
	root, _ := moduleRoot(t)
	files, err := parseTree(root)
	if err != nil {
		t.Fatal(err)
	}
	marked, err := markedFiles(root)
	if err != nil {
		t.Fatal(err)
	}
	read := func(rel string) string {
		b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	if len(cores) == 0 {
		t.Fatal("no core is listed: the test checks nothing")
	}
	for _, v := range coreViolations(cores, files, marked, read("scripts/proofs.sh"), read(".github/workflows/proofs.yml")) {
		t.Error(v)
	}
}

// SECURITY.md says which functions are machine-checked. It names every core,
// and no file as a core that is not one (TEN-637).
func TestSecurityPolicyNamesTheCores(t *testing.T) {
	root, _ := moduleRoot(t)
	b, err := os.ReadFile(filepath.Join(root, "SECURITY.md"))
	if err != nil {
		t.Fatal(err)
	}
	policy := string(b)
	listed := map[string]bool{}
	for _, c := range cores {
		listed[c.File] = true
		if !strings.Contains(policy, "`"+c.File+"`") {
			t.Errorf("SECURITY.md does not name the core %s under What is machine-checked", c.File)
		}
	}
	for _, name := range regexp.MustCompile(`[A-Za-z0-9_./-]+_core\.go`).FindAllString(policy, -1) {
		if !listed[name] {
			t.Errorf("SECURITY.md names %s as machine-checked, and it is no listed core", name)
		}
	}
}

const (
	fixtureImage    = "IMAGE=\"ghcr.io/viperproject/gobra:v26.09@sha256:" + "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef\"\n"
	fixtureWorkflow = "on:\n  push:\n    paths: ['**/*_core.go', '**/*.gobra', 'scripts/proofs.sh', '.github/workflows/proofs.yml']\n" +
		"  pull_request:\n    paths: ['**/*_core.go', '**/*.gobra', 'scripts/proofs.sh', '.github/workflows/proofs.yml']\n" +
		"jobs:\n  gobra:\n    steps:\n      - run: sh scripts/proofs.sh\n"
)

// The checker on a tree where each rule is broken once.
func TestCoreViolationsOnAFixture(t *testing.T) {
	files, err := parseTree("testdata/cores")
	if err != nil {
		t.Fatal(err)
	}
	marked, err := markedFiles("testdata/cores")
	if err != nil {
		t.Fatal(err)
	}
	good := core{
		File:     "internal/p/gate_core.go",
		Claims:   "internal/p/gate_claims.gobra",
		Evidence: []string{"pass"},
		Callers:  map[string][]string{"prove": {"allowed"}},
	}
	for _, c := range []struct {
		name             string
		cores            []core
		script, workflow string
		want             []string
	}{
		{
			name:  "what the rest of the package may not do, and a file with the mark that is no core",
			cores: []core{good}, script: "PACKAGES=\"internal/p\"\n" + fixtureImage, workflow: fixtureWorkflow,
			want: []string{
				"internal/p/use.go: forged makes a pass value: only internal/p/gate_core.go may",
				"internal/p/use.go: fresh makes a pass value: only",
				"internal/p/use.go: several makes a pass value in a list: only",
				"internal/p/use.go: rewritten writes the field ok of a pass: only",
				"internal/p/use.go: (package level) declares a pass by value, a zero value nobody proved: only",
				"internal/p/use.go: (package level) holds a pass by value: only",
				"internal/p/use.go: sneaky names prove, which only allowed may outside internal/p/gate_core.go",
				"internal/p/use.go: keeper.allowed names prove, which only allowed may outside internal/p/gate_core.go",
				"internal/q/wide_core.go carries the header",
				"internal/r/note.go carries the header",
				"internal/s/late_claims.gobra carries the header",
				"internal/s/late_core.go carries the header",
				"internal/t/gate.go carries the header",
				"internal/t/gate_claims.gobra carries the header",
			},
		},
		{
			name: "what a core may not be",
			cores: []core{
				good,
				{File: "internal/q/wide_core.go", Claims: "internal/q/wide_claims.gobra", Evidence: []string{"Token", "loose", "absent"}, Callers: map[string][]string{"nothere": nil}},
				{File: "internal/s/late_core.go", Claims: "internal/s/late_claims.gobra"},
				{File: "internal/t/gate.go", Claims: "internal/p/gate_claims.gobra"},
			},
			script: "PACKAGES=\"internal/p internal/q internal/s internal/t\"\n" + fixtureImage, workflow: fixtureWorkflow,
			want: []string{
				"internal/p/use.go: forged makes", "internal/p/use.go: fresh makes", "internal/p/use.go: several makes", "internal/p/use.go: rewritten writes",
				"internal/p/use.go: (package level) declares", "internal/p/use.go: (package level) holds", "internal/p/use.go: sneaky names prove", "internal/p/use.go: keeper.allowed names prove",
				"internal/q/wide_claims.gobra is listed as a core's file, but it is missing or lacks the header",
				`internal/q/wide_core.go imports "os", which Gobra has no stand-in for`,
				"internal/q/wide_core.go uses generics",
				"internal/q/wide_core.go: the evidence type Token is exported",
				"internal/q/wide_core.go: the evidence type loose is not a struct type declared in it",
				"internal/q/wide_core.go: the evidence type absent is not a struct type declared in it",
				"internal/q/wide_core.go: nothere has a list of callers, but is not a function declared in it",
				"internal/s/late_core.go: the header",
				"internal/t/gate.go: a core's Go file is named *_core.go",
				"internal/p/gate_claims.gobra: a core's claims are a .gobra file beside internal/t/gate.go",
				"internal/r/note.go carries the header",
				"internal/t/gate_claims.gobra carries the header",
			},
		},
		{
			name: "a caller that is listed and no longer asks the core",
			cores: []core{{File: good.File, Claims: good.Claims, Evidence: good.Evidence,
				Callers: map[string][]string{"prove": {"allowed", "forged"}}}},
			script: "PACKAGES=\"internal/p\"\n" + fixtureImage, workflow: fixtureWorkflow,
			want: []string{
				"internal/p/use.go: forged makes", "internal/p/use.go: fresh makes", "internal/p/use.go: several makes", "internal/p/use.go: rewritten writes",
				"internal/p/use.go: (package level) declares", "internal/p/use.go: (package level) holds", "internal/p/use.go: sneaky names prove", "internal/p/use.go: keeper.allowed names prove",
				"internal/p/gate_core.go: forged is listed as a caller of prove and does not name it",
				"internal/q/wide_core.go carries", "internal/r/note.go carries", "internal/s/late_claims.gobra carries", "internal/s/late_core.go carries",
				"internal/t/gate.go carries", "internal/t/gate_claims.gobra carries",
			},
		},
		{
			name:  "a proof run that does not cover the cores",
			cores: []core{good}, script: "PACKAGES=\"internal/x\"\nIMAGE=\"ghcr.io/viperproject/gobra:latest\"\n",
			workflow: strings.Replace(strings.Replace(fixtureWorkflow, "sh scripts/proofs.sh", "true", 1), "'**/*.gobra', ", "", 1),
			want: []string{
				"internal/p/use.go: forged makes", "internal/p/use.go: fresh makes", "internal/p/use.go: several makes", "internal/p/use.go: rewritten writes",
				"internal/p/use.go: (package level) declares", "internal/p/use.go: (package level) holds", "internal/p/use.go: sneaky names prove", "internal/p/use.go: keeper.allowed names prove",
				"internal/q/wide_core.go carries", "internal/r/note.go carries", "internal/s/late_claims.gobra carries", "internal/s/late_core.go carries",
				"internal/t/gate.go carries", "internal/t/gate_claims.gobra carries",
				"scripts/proofs.sh does not verify internal/p, which holds a core",
				"scripts/proofs.sh verifies internal/x, which holds no listed core",
				`scripts/proofs.sh takes Gobra from "ghcr.io/viperproject/gobra:latest"`,
				".github/workflows/proofs.yml does not run scripts/proofs.sh",
				".github/workflows/proofs.yml names the path '**/*.gobra' 1 times",
			},
		},
		{
			name:  "a script with neither line",
			cores: nil, script: "", workflow: fixtureWorkflow,
			want: []string{
				"internal/p/gate_claims.gobra carries", "internal/p/gate_core.go carries", "internal/q/wide_core.go carries", "internal/r/note.go carries",
				"internal/s/late_claims.gobra carries", "internal/s/late_core.go carries", "internal/t/gate.go carries", "internal/t/gate_claims.gobra carries",
				`scripts/proofs.sh has no PACKAGES="..." line`,
				`scripts/proofs.sh has no IMAGE="..." line`,
			},
		},
	} {
		got := coreViolations(c.cores, files, marked, c.script, c.workflow)
		for _, w := range c.want {
			n := 0
			for _, g := range got {
				if strings.Contains(g, w) {
					n++
				}
			}
			if n != 1 {
				t.Errorf("%s: %d violations contain %q, want 1", c.name, n, w)
			}
		}
		if len(got) != len(c.want) {
			t.Errorf("%s: %d violations, want %d:\n%s", c.name, len(got), len(c.want), strings.Join(got, "\n"))
		}
	}
}
