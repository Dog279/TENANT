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

// plainChild is releaseChild with a Tenant that carries no project key (a
// fork's build that sets none), so it can check no signature. The repository
// answers a request for a release's checksums with published (or err), and
// asked records what it was asked.
func plainChild(t *testing.T, published []byte, err error) (u *childUpdater, dir string, asked *[]string) {
	t.Helper()
	u, dir = releaseChild(t)
	carryKeys(t, "")
	asked = new([]string)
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
func TestChildWithNoKeyAsksTheRepository(t *testing.T) {
	ctx := context.Background()
	genuine := bytes.Repeat([]byte("genuine "), 64)
	tampered := append(bytes.Repeat([]byte("genuine "), 63), []byte("evil!!!!")...)
	asset, sums, sig := release("3.0.0", genuine, releaseSigner)
	_, forgedSums, forgedSig := release("3.0.0", tampered, releaseSigner)
	otherOnly := bytes.ReplaceAll(sums, []byte(asset), []byte("tenant_3.0.0_plan9_arm.tar.gz"))

	for name, p := range map[string]fleet.Update{
		"a release with a project signature this machine cannot check": opening("3.0.0", genuine, asset, sums, sig),
		"a signature that is junk is not looked at":                    opening("3.0.0", genuine, asset, sums, []byte("junk")),
		"a release that carries no project signature":                  opening("3.0.0", genuine, asset, sums, nil),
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
			// What goes to the swap's verdict (TEN-636): no key, no
			// signature, and the release's checksums.
			if got, want := u.checked.String(), `rule "release", 0 keys, signed false, listed true, hashed false`; got != want {
				t.Errorf("checked %s, want %s: the release rule with no key and the checksums listed", got, want)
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
		// hash, and sends checksums (and a signature) that agree with it.
		"a changed archive, with the master's checksums agreeing": {published: sums, p: opening("3.0.0", tampered, asset, forgedSums, forgedSig),
			want: []string{"they give another SHA-256 for " + asset, "release 3.0.0 of " + testReleaseRepo}},
		"a release that lists no archive for this machine": {published: otherOnly, p: opening("3.0.0", genuine, asset, sums, sig),
			want: []string{"lists no " + asset}},
		"an empty answer": {published: nil, p: opening("3.0.0", genuine, asset, sums, sig),
			want: []string{"lists no " + asset}},
		// No way to the repository: refused, with what to do on the machine.
		"the repository cannot be reached": {fetchErr: offline, p: opening("3.0.0", genuine, asset, sums, sig),
			want: []string{"did not get them", "no such host", "`tenant update --version v3.0.0`", "`tenant child updates master`"}},
		// The version is the master's word and goes into an address.
		"a version that is no version": {published: sums, notAsked: true,
			p:    opening(badVersion, genuine, selfupdate.AssetName(badVersion, runtime.GOOS, runtime.GOARCH), sums, sig),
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
			data.Asset, data.Checksums, data.Signature, data.Data = "", nil, nil, genuine[:10]
			if _, err := u.piece(ctx, data); err == nil {
				t.Fatal("a piece after a refused opening was taken")
			}
			nothingArrived(t, u, dir, name+", then a piece")
		})
	}

	// A machine that can check a signature is never talked down to this.
	t.Run("a Tenant that carries the project key keeps to signatures, and asks nobody", func(t *testing.T) {
		u, dir := releaseChild(t) // its repository fails the test when asked
		if _, err := u.piece(ctx, opening("3.0.0", tampered, asset, forgedSums, sig)); err == nil || !strings.Contains(err.Error(), "project signature does not verify") {
			t.Fatalf("%v", err)
		}
		if ack, err := u.piece(ctx, opening("3.0.0", genuine, asset, sums, nil)); err == nil || !strings.Contains(err.Error(), "sent no project signature") {
			t.Fatalf("no signature, by a Tenant that carries a key: %+v, %v", ack, err)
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
			t.Errorf("with no key, status says %q", line)
		}
		_, pub := projectKey(releaseSigner)
		carryKeys(t, pub)
		if line := updatesLine(c); !strings.Contains(line, "its signature verifies here with the project key this Tenant carries") {
			t.Errorf("with the key, status says %q", line)
		}
	})
}
