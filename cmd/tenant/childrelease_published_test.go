package main

import (
	"bytes"
	"context"
	"errors"
	"runtime"
	"slices"
	"strings"
	"testing"

	"tenant/internal/fleet"
	"tenant/internal/selfupdate"
)

// plainChild is releaseChild on a machine as the install script leaves it:
// no cosign, and a Tenant that carries no project key. The repository
// answers a request for a release's checksums with published (or err), and
// asked records what it was asked.
func plainChild(t *testing.T, published []byte, err error) (u *childUpdater, dir string, asked *[]string) {
	t.Helper()
	u, dir = releaseChild(t)
	asked = new([]string)
	childHasCosign = func() bool { return false }
	childCosign = func(context.Context, ...string) error {
		t.Error("cosign was run on a machine that has none")
		return errors.New("no cosign")
	}
	childFetchChecksums = func(_ context.Context, repo, v string) ([]byte, error) {
		*asked = append(*asked, repo+" "+v)
		return published, err
	}
	return u, dir, asked
}

// A machine that can check no signature asks the repository its own Tenant
// was built from for the release's checksums, and takes the archive only if
// they list it with the hash the master named. What the master sends as the
// release's checksums decides nothing.
func TestChildWithNoCosignAsksTheRepository(t *testing.T) {
	ctx := context.Background()
	genuine := bytes.Repeat([]byte("genuine "), 64)
	tampered := append(bytes.Repeat([]byte("genuine "), 63), []byte("evil!!!!")...)
	asset, sums, bundle := release("3.0.0", genuine, testReleaseRepo)
	_, forgedSums, forgedBundle := release("3.0.0", tampered, testReleaseRepo)
	otherOnly := bytes.ReplaceAll(sums, []byte(asset), []byte("tenant_3.0.0_plan9_arm.tar.gz"))

	for name, p := range map[string]fleet.Update{
		"a release with a signature bundle this machine cannot check": opening("3.0.0", genuine, asset, sums, bundle),
		"a release that carries no signature bundle":                  opening("3.0.0", genuine, asset, sums, nil),
	} {
		t.Run(name, func(t *testing.T) {
			u, _, asked := plainChild(t, sums, nil)
			ack, err := u.piece(ctx, p)
			if err != nil || ack.Rule != "release" || ack.Verified != fleet.VerifiedPublished || ack.Received != 0 {
				t.Fatalf("the opening: %+v, %v; want it taken, checked against the repository", ack, err)
			}
			if want := []string{testReleaseRepo + " 3.0.0"}; !slices.Equal(*asked, want) {
				t.Errorf("asked %q, want %q: this Tenant's own repository, for the version named", *asked, want)
			}
			data := fleet.Update{Version: "3.0.0", SHA256: shaOf(genuine), Size: int64(len(genuine)), Data: genuine[:100]}
			if ack, err := u.piece(ctx, data); err != nil || ack.Received != 100 {
				t.Fatalf("a piece: %+v, %v", ack, err)
			}
			// Another archive's piece, which no opening checked, is refused.
			other := fleet.Update{Version: "3.0.0", SHA256: shaOf(tampered), Size: int64(len(tampered)), Data: tampered[:100]}
			if _, err := u.piece(ctx, other); err == nil {
				t.Fatal("a piece of an archive no opening checked was taken")
			}
		})
	}

	offline := errors.New("dial tcp: lookup github.com: no such host")
	badVersion := "3.0.0/../../../other/repo/releases/download/v1"
	for name, tc := range map[string]struct {
		published []byte
		fetchErr  error
		p         fleet.Update
		want      []string
		notAsked  bool
	}{
		// The case the rule exists for: the master names a changed archive's
		// hash, and sends checksums (and a bundle) that agree with it.
		"a changed archive, with the master's checksums agreeing": {published: sums, p: opening("3.0.0", tampered, asset, forgedSums, forgedBundle),
			want: []string{"they give another SHA-256 for " + asset, "release 3.0.0 of " + testReleaseRepo}},
		"a release that lists no archive for this machine": {published: otherOnly, p: opening("3.0.0", genuine, asset, sums, bundle),
			want: []string{"lists no " + asset}},
		"an empty answer": {published: nil, p: opening("3.0.0", genuine, asset, sums, bundle),
			want: []string{"lists no " + asset}},
		// No way to the repository: refused, with what to do on the machine.
		"the repository cannot be reached": {fetchErr: offline, p: opening("3.0.0", genuine, asset, sums, bundle),
			want: []string{"did not get them", "no such host", "`tenant update --version v3.0.0`", "`tenant child updates master`"}},
		// The version is the master's word and goes into an address.
		"a version that is no version": {published: sums, notAsked: true,
			p:    opening(badVersion, genuine, selfupdate.AssetName(badVersion, runtime.GOOS, runtime.GOARCH), sums, bundle),
			want: []string{"is not a release's version"}},
	} {
		t.Run(name, func(t *testing.T) {
			u, dir, asked := plainChild(t, tc.published, tc.fetchErr)
			ack, err := u.piece(ctx, tc.p)
			if err == nil || !strings.Contains(err.Error(), "nothing was changed") {
				t.Fatalf("%+v, %v; want a refusal", ack, err)
			}
			for _, want := range tc.want {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("the refusal does not say %q:\n%v", want, err)
				}
			}
			if tc.notAsked != (len(*asked) == 0) {
				t.Errorf("the repository was asked %q", *asked)
			}
			nothingArrived(t, u, dir, name)
			// And the archive's pieces after a refused opening are refused too.
			data := tc.p
			data.Asset, data.Checksums, data.Bundle, data.Data = "", nil, nil, genuine[:10]
			if _, err := u.piece(ctx, data); err == nil {
				t.Fatal("a piece after a refused opening was taken")
			}
			nothingArrived(t, u, dir, name+", then a piece")
		})
	}

	// A machine that can check a signature is never talked down to this.
	t.Run("a machine with cosign refuses a signature that does not verify, and asks nobody", func(t *testing.T) {
		u, dir := releaseChild(t) // its repository fails the test when asked
		if _, err := u.piece(ctx, opening("3.0.0", tampered, asset, forgedSums, bundle)); err == nil || !strings.Contains(err.Error(), "signature does not verify") {
			t.Fatalf("%v", err)
		}
		if _, err := u.piece(ctx, opening("3.0.0", genuine, asset, sums, nil)); err == nil || !strings.Contains(err.Error(), "carries no signature bundle") {
			t.Fatalf("no bundle, with cosign there: %v", err)
		}
		nothingArrived(t, u, dir, "a machine with cosign")
	})
	t.Run("a Tenant that carries the project key keeps to signatures, cosign or none", func(t *testing.T) {
		u, dir := releaseChild(t)
		_, pub := projectKey(1)
		carryKeys(t, pub)
		childHasCosign = func() bool { return false }
		childCosign = func(context.Context, ...string) error {
			return errors.New("cosign is not installed on this machine, and the release's signature is verified with it")
		}
		for name, p := range map[string]fleet.Update{"a bundle and no project signature": opening("3.0.0", genuine, asset, sums, bundle), "neither": opening("3.0.0", genuine, asset, sums, nil)} {
			if ack, err := u.piece(ctx, p); err == nil {
				t.Fatalf("%s: taken (%+v) by a Tenant that carries a key and was sent no project signature", name, ack)
			}
		}
		nothingArrived(t, u, dir, "a keyed Tenant")
	})

	// Status says which check this machine makes.
	t.Run("status", func(t *testing.T) {
		_, dir, _ := plainChild(t, nil, nil)
		c, err := fleet.LoadChild(fleet.ChildPath(dir))
		if err != nil {
			t.Fatal(err)
		}
		if line := updatesLine(c); !strings.Contains(line, "by the checksums this machine fetches from there itself") || !strings.Contains(line, testReleaseRepo) {
			t.Errorf("with no cosign, status says %q", line)
		}
		childHasCosign = func() bool { return true }
		if line := updatesLine(c); !strings.Contains(line, "its signature verifies here as "+testReleaseRepo+"'s release") {
			t.Errorf("with cosign, status says %q", line)
		}
	})
}
