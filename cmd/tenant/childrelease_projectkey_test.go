package main

// childrelease_projectkey_test.go (TEN-542): a child on the default rule
// whose binary carries the project key takes a release whose project
// signature verifies, with no tool on the machine, and no other: a signature
// that is wrong, or none at all, refuses the update.

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"tenant/internal/fleet"
)

func TestChildProjectKeyRefusals(t *testing.T) {
	ctx := context.Background()
	genuine := bytes.Repeat([]byte("genuine "), 64)
	priv1, pub1 := projectKey(1)
	priv2, pub2 := projectKey(2)
	priv3, _ := projectKey(3)
	asset, sums, good := release("3.0.0", genuine, 1)
	tamperedSums := append(bytes.Clone(sums), []byte(strings.Repeat("1", 64)+"  tenant_3.0.0_plan9_arm.tar.gz\n")...)
	withSig := func(sums, sig []byte) fleet.Update { return opening("3.0.0", genuine, asset, sums, sig) }

	for name, tc := range map[string]struct {
		keys string
		p    fleet.Update
		want string
	}{
		"tampered checksums":           {pub1, withSig(tamperedSums, good), "project signature does not verify"},
		"a signature by another key":   {pub1 + "," + pub2, withSig(sums, projectSign(priv3, sums)), "project signature does not verify"},
		"a signature for another file": {pub1, withSig(sums, projectSign(priv1, []byte("another file"))), "project signature does not verify"},
		"a malformed signature":        {pub1, withSig(sums, []byte("not a signature")), "malformed"},
		"an over-long signature":       {pub1, withSig(sums, bytes.Repeat([]byte("A"), fleet.MaxReleaseSignature)), "malformed"},
		"a key that does not read":     {pub1 + ",", withSig(sums, good), "project key does not read"},
		"an over-long key list":        {strings.Repeat(pub1, 4), withSig(sums, good), "project key does not read"},
		// None sent: refused, and it says what the master may be missing.
		"no signature for a binary that carries a key": {pub1, withSig(sums, nil), "sent no project signature with the release"},
		// A good signature does not make a wrong archive, or a wrong name, right.
		"a good signature over checksums that do not list this archive": {pub1, func() fleet.Update {
			other := bytes.ReplaceAll(sums, []byte(asset), []byte("tenant_3.0.0_plan9_arm.tar.gz"))
			return withSig(other, projectSign(priv1, other))
		}(), "list no " + asset},
		"a good signature, the master's hash for another archive": {pub1, func() fleet.Update {
			p := withSig(sums, good)
			p.SHA256 = shaOf([]byte("a tampered archive"))
			return p
		}(), "list another SHA-256"},
		"a good signature, another system's archive": {pub1, func() fleet.Update {
			p := withSig(sums, good)
			p.Asset = "tenant_3.0.0_plan9_arm.tar.gz"
			return p
		}(), "not " + asset},
	} {
		t.Run(name, func(t *testing.T) {
			u, dir := releaseChild(t) // its repository fails the test when asked
			carryKeys(t, tc.keys)
			ack, err := u.piece(ctx, tc.p)
			if err == nil || !strings.Contains(err.Error(), tc.want) || !strings.Contains(err.Error(), "nothing was changed") {
				t.Fatalf("%+v, %v; want a refusal with %q", ack, err, tc.want)
			}
			nothingArrived(t, u, dir, name)
		})
	}

	// A key decides alone: the repository the binary names plays no part.
	t.Run("a key, no repository, and no signature sent", func(t *testing.T) {
		u, dir := releaseChild(t)
		carryKeys(t, pub1)
		childReleaseRepo = func() string { return "" }
		if _, err := u.piece(ctx, withSig(sums, nil)); err == nil || !strings.Contains(err.Error(), "sent no project signature with the release") {
			t.Fatalf("%v", err)
		}
		nothingArrived(t, u, dir, "a key and no repository")
	})

	for name, tc := range map[string]struct {
		keys, repo string
		p          fleet.Update
	}{
		"signed with the only key":          {pub1, testReleaseRepo, withSig(sums, good)},
		"signed with the second key of two": {pub1 + "," + pub2, testReleaseRepo, withSig(sums, projectSign(priv2, sums))},
		"a key and no repository":           {pub1, "", withSig(sums, good)},
	} {
		t.Run(name, func(t *testing.T) {
			u, _ := releaseChild(t)
			carryKeys(t, tc.keys)
			childReleaseRepo = func() string { return tc.repo }
			ack, err := u.piece(ctx, tc.p)
			if err != nil || ack.Rule != "release" || ack.Verified != fleet.VerifiedProjectKey || ack.Received != 0 {
				t.Fatalf("%+v, %v; want it taken with the project key", ack, err)
			}
			p := fleet.Update{Version: "3.0.0", SHA256: shaOf(genuine), Size: int64(len(genuine)), Data: genuine[:100]}
			if ack, err := u.piece(ctx, p); err != nil || ack.Received != 100 {
				t.Fatalf("a piece: %+v, %v", ack, err)
			}
		})
	}
}

// Status says what the default rule verifies with on this build.
func TestUpdatesLineProjectKey(t *testing.T) {
	_, pub := projectKey(1)
	prev := childReleaseRepo
	t.Cleanup(func() { childReleaseRepo = prev })
	for _, tc := range []struct{ keys, repo, want string }{
		{"", "acme/tenant", "it is acme/tenant's release by the checksums this machine fetches from there itself"},
		{pub, "acme/tenant", "verifies here with the project key this Tenant carries"},
		{pub, "", "verifies here with the project key this Tenant carries"},
		{pub + ",", "acme/tenant", "refused: this build's project key does not read"},
		{"", "", "refused: this build of Tenant names no release"},
	} {
		carryKeys(t, tc.keys)
		childReleaseRepo = func() string { return tc.repo }
		if got := updatesLine(fleet.Child{}); !strings.Contains(got, tc.want) {
			t.Errorf("keys %q repo %q: %s", tc.keys, tc.repo, got)
		}
	}
}

// The master says which check a machine passed, and nothing a machine
// makes up.
func TestRuleWordsSayWhichCheck(t *testing.T) {
	for verified, want := range map[string]string{
		fleet.VerifiedProjectKey: "with the project key its own Tenant carries",
		fleet.VerifiedPublished:  "fetched the release's checksums itself",
		"":                       "against the release its own Tenant was built from",
		"cosign":                 "against the release its own Tenant was built from", // an older child's word
		"\x1b[2Jpwned":           "against the release its own Tenant was built from",
	} {
		if got := ruleWords(string(fleet.UpdatesRelease), verified); !strings.Contains(got, want) || strings.Contains(got, "pwned") {
			t.Errorf("%q: %s", verified, got)
		}
	}
}
