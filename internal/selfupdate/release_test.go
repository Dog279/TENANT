package selfupdate

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestAssetName(t *testing.T) {
	for _, tc := range []struct{ goos, goarch, want string }{
		{"linux", "amd64", "tenant_0.3.0_linux_x86_64.tar.gz"},
		{"linux", "arm64", "tenant_0.3.0_linux_aarch64.tar.gz"},
		{"darwin", "amd64", "tenant_0.3.0_darwin_x86_64.tar.gz"},
		{"darwin", "arm64", "tenant_0.3.0_darwin_aarch64.tar.gz"},
		{"windows", "amd64", "tenant_0.3.0_windows_x86_64.zip"},
		{"windows", "arm64", "tenant_0.3.0_windows_aarch64.zip"},
	} {
		if got := AssetName("0.3.0", tc.goos, tc.goarch); got != tc.want {
			t.Errorf("AssetName(0.3.0, %s, %s) = %q, want %q", tc.goos, tc.goarch, got, tc.want)
		}
	}
}

// ParseAssetName reads back what AssetName wrote, a development build's long
// version included, and nothing else: the name is all a build handed to
// `tenant fleet update --build` says of itself.
func TestParseAssetName(t *testing.T) {
	for _, v := range []string{"0.3.0", "0.3.0-rc.2", "0.3.0-dev.20261126193000.e56d774.dirty"} {
		for _, goos := range []string{"linux", "darwin", "windows"} {
			for _, goarch := range []string{"amd64", "arm64"} {
				name := AssetName(v, goos, goarch)
				gv, gos, garch, ok := ParseAssetName(name)
				if !ok || gv != v || gos != goos || garch != goarch {
					t.Errorf("ParseAssetName(%q) = %q, %q, %q, %v", name, gv, gos, garch, ok)
				}
			}
		}
	}
	for _, name := range []string{
		"", "tenant", "tenant.exe", "tenant_0.3.0_linux_x86_64", "tenant_0.3.0_linux_x86_64.tgz",
		"tenant_0.3.0_linux_x86_64.zip",      // a zip is Windows's
		"tenant_0.3.0_windows_x86_64.tar.gz", // and Windows's is a zip
		"tenant_0.3.0_linux_riscv64.tar.gz",  // no release is built for it
		"tenant__linux_x86_64.tar.gz", "tenant_0.3.0__x86_64.tar.gz", "tenant_linux_x86_64.tar.gz",
		"other_0.3.0_linux_x86_64.tar.gz", "checksums.txt",
	} {
		if v, goos, goarch, ok := ParseAssetName(name); ok {
			t.Errorf("ParseAssetName(%q) = %q, %q, %q: accepted", name, v, goos, goarch)
		}
	}
}

func TestVersionOf(t *testing.T) {
	for tag, want := range map[string]string{"v0.3.0": "0.3.0", "0.3.0": "0.3.0", "v1.0.0-rc.1": "1.0.0-rc.1", "vv1": "v1"} {
		if got := VersionOf(tag); got != want {
			t.Errorf("VersionOf(%q) = %q, want %q", tag, got, want)
		}
	}
}

// Newest is the highest version among a repository's releases, whatever
// order GitHub lists them in: a release beats its own candidates, and drafts
// and tags that are no version are passed over.
func TestNewest(t *testing.T) {
	lists := map[string]string{
		// A maintenance release made last, a draft of something higher, a tag
		// that is not a version.
		"/repos/o/rc/releases": `[{"tag_name":"v0.2.1","assets":[]},` +
			`{"tag_name":"v0.4.0","draft":true,"assets":[]},{"tag_name":"nightly","assets":[]},` +
			`{"tag_name":"v0.3.0-rc.2","prerelease":true,"assets":[]},` +
			`{"tag_name":"v0.3.0-rc.10","prerelease":true,"assets":[{"name":"checksums.txt","url":"https://api/assets/7"}]},` +
			`{"tag_name":"v0.2.0","assets":[]}]`,
		"/repos/o/full/releases": `[{"tag_name":"v0.3.0-rc.3","prerelease":true,"assets":[]},{"tag_name":"v0.3.0","assets":[]},{"tag_name":"v0.2.0","assets":[]}]`,
		// Two versions under way at once: 0.4.0 at its candidate, 0.5.0 at an
		// alpha and a beta, and a prerelease under a word of its own.
		"/repos/o/stages/releases": `[{"tag_name":"v0.5.0-pre.1","assets":[]},{"tag_name":"v0.5.0-beta.1","assets":[]},{"tag_name":"v0.5.0-alpha.3","assets":[]},` +
			`{"tag_name":"v0.4.0-rc.1","assets":[]},{"tag_name":"v0.4.0-beta.2","assets":[]},{"tag_name":"v0.3.0","assets":[]}]`,
		"/repos/o/alphas/releases": `[{"tag_name":"v0.4.0-alpha.2","assets":[]},{"tag_name":"v0.4.0-alpha.1","assets":[]}]`,
		// What GitHub calls latest: for "stages" the release on the page, and
		// for "far" one that has scrolled off the page behind newer alphas.
		"/repos/o/stages/releases/latest": `{"tag_name":"v0.3.0","assets":[]}`,
		"/repos/o/far/releases":           `[{"tag_name":"v0.9.0-alpha.2","assets":[]},{"tag_name":"v0.9.0-alpha.1","assets":[]}]`,
		"/repos/o/far/releases/latest":    `{"tag_name":"v0.8.0","assets":[]}`,
		"/repos/o/none/releases":          `[{"tag_name":"nightly","assets":[]},{"tag_name":"v9.0.0","draft":true,"assets":[]}]`,
		"/repos/o/empty/releases":         `[]`,
		"/repos/o/cut/releases":           `[{"tag_name":"v0.2.0","assets":[]},{"tag_name":"v0.3`,
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, ok := lists[r.URL.Path]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		fmt.Fprint(w, body)
	}))
	defer srv.Close()
	ctx := context.Background()

	rel, err := Newest(ctx, srv.Client(), srv.URL, "o/rc", "", StageRC)
	if err != nil || rel.Tag != "v0.3.0-rc.10" || rel.Assets["checksums.txt"] != "https://api/assets/7" {
		t.Errorf("Newest = %+v, %v; want v0.3.0-rc.10 with its asset: rc.10 is after rc.2, a draft and a word are no release", rel, err)
	}
	if rel, err := Newest(ctx, srv.Client(), srv.URL, "o/full", "", StageRC); err != nil || rel.Tag != "v0.3.0" {
		t.Errorf("Newest = %+v, %v; want v0.3.0: the release is after its candidates", rel, err)
	}
	// A computer is offered nothing less finished than the stage it runs: a
	// candidate of 0.4.0 is not moved onto 0.5.0's alpha or beta.
	for floor, want := range map[int]string{
		StageRelease: "v0.3.0",
		StageRC:      "v0.4.0-rc.1",
		StageBeta:    "v0.5.0-beta.1",
		StageAlpha:   "v0.5.0-beta.1", // the beta of 0.5.0 is after its alphas
		StageOther:   "v0.5.0-pre.1",  // "pre" is after "beta" by its letters, and only a computer on such a word is offered it
	} {
		if rel, err := Newest(ctx, srv.Client(), srv.URL, "o/stages", "", floor); err != nil || rel.Tag != want {
			t.Errorf("Newest at stage %d = %+v, %v; want %s", floor, rel, err, want)
		}
	}
	if rel, err := Newest(ctx, srv.Client(), srv.URL, "o/alphas", "", StageAlpha); err != nil || rel.Tag != "v0.4.0-alpha.2" {
		t.Errorf("Newest for a computer on an alpha = %+v, %v; want v0.4.0-alpha.2", rel, err)
	}
	if rel, err := Newest(ctx, srv.Client(), srv.URL, "o/alphas", "", StageBeta); err == nil || !strings.Contains(err.Error(), "no release") {
		t.Errorf("Newest for a computer on a beta, with only alphas published = %+v, %v; want none", rel, err)
	}
	for repo, want := range map[string]string{"o/none": "no release", "o/empty": "no release", "o/cut": "/repos/o/cut/releases", "o/missing": "no such release"} {
		if rel, err := Newest(ctx, srv.Client(), srv.URL, repo, "", StageOther); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("Newest(%s) = %+v, %v; want an error mentioning %q", repo, rel, err, want)
		}
	}

	// Offers is the same question asked for all four stages at once, with
	// GitHub's latest release as the stable one.
	tags := func(offers []Offer) string {
		var s []string
		for _, o := range offers {
			tag := "none"
			if o.Found {
				tag = o.Release.Tag
			}
			s = append(s, StageName(o.Stage)+"="+tag)
		}
		return strings.Join(s, " ")
	}
	for repo, want := range map[string]string{
		"o/stages": "stable=v0.3.0 rc=v0.4.0-rc.1 beta=v0.5.0-beta.1 alpha=v0.5.0-beta.1",
		"o/alphas": "stable=none rc=none beta=none alpha=v0.4.0-alpha.2",       // nothing but alphas yet
		"o/far":    "stable=v0.8.0 rc=v0.8.0 beta=v0.8.0 alpha=v0.9.0-alpha.2", // the release is off the page, and still what rc and beta offer
		"o/full":   "stable=v0.3.0 rc=v0.3.0 beta=v0.3.0 alpha=v0.3.0",         // no latest answer: the page's own release
	} {
		offers, err := Offers(ctx, srv.Client(), srv.URL, repo, "")
		if err != nil || tags(offers) != want {
			t.Errorf("Offers(%s) = %s, %v; want %s", repo, tags(offers), err, want)
		}
	}
	if _, err := Offers(ctx, srv.Client(), srv.URL, "o/missing", ""); err == nil {
		t.Error("Offers for a repository that is not there: no error")
	}
}

func TestStageNames(t *testing.T) {
	for name, want := range map[string]int{"stable": StageRelease, "rc": StageRC, "beta": StageBeta, "alpha": StageAlpha, " Beta ": StageBeta} {
		if got, ok := StageByName(name); !ok || got != want {
			t.Errorf("StageByName(%q) = %d, %v; want %d", name, got, ok, want)
		}
	}
	for _, name := range []string{"", "release", "nightly", "dev", "other"} {
		if got, ok := StageByName(name); ok {
			t.Errorf("StageByName(%q) = %d: not a stage a computer follows", name, got)
		}
	}
	if StageName(StageOther) != "" || StageName(StageRelease) != "stable" {
		t.Errorf("StageName: %q, %q", StageName(StageOther), StageName(StageRelease))
	}
}

func TestStage(t *testing.T) {
	for v, want := range map[string]int{
		"0.4.0": StageRelease, "v0.4.0": StageRelease, "0.4.0+own": StageRelease,
		"0.4.0-rc.1": StageRC, "v0.3.0-rc.5": StageRC, "0.3.0-rc.3.1+own": StageRC,
		"0.4.0-beta.2": StageBeta, "0.4.0-beta": StageBeta,
		"0.4.0-alpha.1": StageAlpha, "v0.4.0-alpha.1": StageAlpha,
		// Only those three words are stages: nothing is guessed from a likeness.
		"0.4.0-rc1": StageOther, "0.4.0-RC.1": StageOther, "0.4.0-pre.1": StageOther, "0.4.0-dev.20261126193000.e56d774": StageOther,
		"": StageOther, "nightly": StageOther, "rc.1": StageOther,
	} {
		if got := Stage(v); got != want {
			t.Errorf("Stage(%q) = %d, want %d", v, got, want)
		}
	}
}

// PublishedChecksums asks the repository's own download address, over HTTPS
// all the way, and reads no more than a checksums file can be.
func TestPublishedChecksums(t *testing.T) {
	const sums = "aa11  tenant_1.2.3_linux_x86_64.tar.gz\n"
	plain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, "bb22  tenant_1.2.3_linux_x86_64.tar.gz\n")
	}))
	defer plain.Close()
	var asked []string
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked = append(asked, r.URL.Path)
		if r.Header.Get("Authorization") != "" {
			t.Error("a token was sent: this is the address anyone fetches")
		}
		switch r.URL.Path {
		case "/o/r/releases/download/v1.2.3/checksums.txt":
			http.Redirect(w, r, "/storage/v1.2.3", http.StatusFound) // as GitHub does, to its storage
		case "/storage/v1.2.3":
			fmt.Fprint(w, sums)
		case "/o/r/releases/download/v6.6.6/checksums.txt":
			http.Redirect(w, r, plain.URL+"/sums", http.StatusFound) // off HTTPS
		case "/o/r/releases/download/v7.7.7/checksums.txt":
			_, _ = w.Write(make([]byte, MaxChecksums+1))
		case "/o/r/releases/download/v8.8.8/checksums.txt":
			w.WriteHeader(http.StatusBadGateway)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	ctx := context.Background()

	got, err := PublishedChecksums(ctx, srv.Client(), srv.URL, "o/r", "v1.2.3")
	if err != nil || string(got) != sums {
		t.Fatalf("PublishedChecksums = %q, %v; want the file, through the redirect", got, err)
	}
	if want := []string{"/o/r/releases/download/v1.2.3/checksums.txt", "/storage/v1.2.3"}; !slices.Equal(asked, want) {
		t.Errorf("asked %q, want %q", asked, want)
	}
	for tag, want := range map[string]string{
		"v6.6.6": "not https",
		"v7.7.7": "no checksums.txt",
		"v8.8.8": "502",
		"v9.9.9": "publishes no checksums.txt for a release v9.9.9",
	} {
		if got, err := PublishedChecksums(ctx, srv.Client(), srv.URL, "o/r", tag); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %q, %v; want an error mentioning %q", tag, got, err, want)
		}
	}
	// An address that is not HTTPS is not asked at all.
	if got, err := PublishedChecksums(ctx, plain.Client(), plain.URL, "o/r", "v1.2.3"); err == nil || !strings.Contains(err.Error(), "not an https address") {
		t.Errorf("a plain address: %q, %v; want it refused", got, err)
	}
}

func TestPre(t *testing.T) {
	for v, want := range map[string]bool{"0.3.0-rc.3": true, "v0.3.0-rc.3": true, "0.3.0-dev.20261126": true, "0.3.0-rc.3+esxi": true,
		"0.3.0": false, "v0.3.0": false, "0.3.0+esxi": false, "0.3.0+build-7": false, "": false, "nightly": false, "nightly-2": false} {
		if got := Pre(v); got != want {
			t.Errorf("Pre(%q) = %v, want %v", v, got, want)
		}
	}
}

func TestLatestAndByTag(t *testing.T) {
	var seen http.Header
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = r.Header.Clone()
		switch r.URL.Path {
		case "/repos/o/r/releases/latest":
			fmt.Fprint(w, `{"tag_name":"v1.2.3","assets":[`+
				`{"name":"checksums.txt","url":"https://api/assets/1","browser_download_url":"https://web/1"},`+
				`{"name":"tenant_1.2.3_linux_x86_64.tar.gz","url":"https://api/assets/2","browser_download_url":"https://web/2"}]}`)
		case "/repos/o/r/releases/tags/v1.0.0":
			fmt.Fprint(w, `{"tag_name":"v1.0.0","assets":[]}`)
		case "/repos/limited/r/releases/latest":
			w.Header().Set("X-RateLimit-Remaining", "0")
			w.Header().Set("X-RateLimit-Reset", strconv.FormatInt(time.Now().Add(20*time.Minute).Unix(), 10))
			w.WriteHeader(http.StatusForbidden)
		case "/repos/broken/r/releases/latest":
			w.WriteHeader(http.StatusBadGateway)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	ctx := context.Background()

	rel, err := Latest(ctx, srv.Client(), srv.URL, "o/r", "tok")
	if err != nil {
		t.Fatal(err)
	}
	if rel.Tag != "v1.2.3" || len(rel.Assets) != 2 ||
		rel.Assets["checksums.txt"] != "https://api/assets/1" ||
		rel.Assets["tenant_1.2.3_linux_x86_64.tar.gz"] != "https://api/assets/2" {
		t.Fatalf("Latest = %+v; want the tag and the two API asset URLs", rel)
	}
	if got := seen.Get("Accept"); got != "application/vnd.github+json" {
		t.Errorf("Accept = %q", got)
	}
	if got := seen.Get("Authorization"); got != "Bearer tok" {
		t.Errorf("Authorization = %q, want the bearer", got)
	}

	rel, err = ByTag(ctx, srv.Client(), srv.URL, "o/r", "v1.0.0", "")
	if err != nil {
		t.Fatal(err)
	}
	if rel.Tag != "v1.0.0" || len(rel.Assets) != 0 {
		t.Fatalf("ByTag = %+v", rel)
	}
	if _, ok := seen["Authorization"]; ok {
		t.Error("no token, yet an Authorization header was sent")
	}

	for _, tc := range []struct {
		name string
		call func() error
		want string
	}{
		{"missing tag", func() error { _, err := ByTag(ctx, srv.Client(), srv.URL, "o/r", "v9.9.9", ""); return err }, "no such release"},
		{"rate limited", func() error { _, err := Latest(ctx, srv.Client(), srv.URL, "limited/r", ""); return err }, "rate limit"},
		{"other status", func() error { _, err := Latest(ctx, srv.Client(), srv.URL, "broken/r", ""); return err }, "502"},
	} {
		err := tc.call()
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want one mentioning %q", tc.name, err, tc.want)
		}
	}
}

func TestDownload(t *testing.T) {
	payload := bytes.Repeat([]byte("tenant!"), 100_000)
	var seen http.Header
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = r.Header.Clone()
		if r.URL.Path != "/asset" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_, _ = w.Write(payload)
	}))
	defer srv.Close()
	ctx := context.Background()
	dir := t.TempDir()
	dest := filepath.Join(dir, "a.tar.gz")

	if err := Download(ctx, srv.Client(), srv.URL+"/asset", "tok", dest); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(dest); !bytes.Equal(got, payload) {
		t.Fatalf("downloaded %d bytes, want %d", len(got), len(payload))
	}
	if got := seen.Get("Accept"); got != "application/octet-stream" {
		t.Errorf("Accept = %q", got)
	}
	if got := seen.Get("Authorization"); got != "Bearer tok" {
		t.Errorf("Authorization = %q", got)
	}

	err := Download(ctx, srv.Client(), srv.URL+"/missing", "", filepath.Join(dir, "b.tar.gz"))
	if err == nil || !strings.Contains(err.Error(), "404") {
		t.Fatalf("404: err = %v", err)
	}
	if names := dirNames(t, dir); len(names) != 1 || names[0] != "a.tar.gz" {
		t.Fatalf("dir holds %v; want only a.tar.gz: no partial file, no temp leftovers", names)
	}
}

// dirNames is what a directory holds, so a test can prove temp files are
// renamed away, never left behind.
func dirNames(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	names := make([]string, len(entries))
	for i, e := range entries {
		names[i] = e.Name()
	}
	return names
}

// Compare orders versions by their numbers, then a pre-release before its
// release and one pre-release from the next (a release candidate from the
// one after it, a development build from both), and refuses what is not a
// version (a fleet machine's reported version is its own word, and anything
// may be in it).
func TestCompare(t *testing.T) {
	for _, tc := range []struct {
		a, b string
		c    int
		ok   bool
	}{
		{"1.2.3", "1.2.3", 0, true},
		{"v1.2.3", "1.2.3", 0, true},
		{"1.2.3", "1.2.10", -1, true},
		{"1.10.0", "1.9.9", 1, true},
		{"2.0", "2.0.0", 0, true},
		{"1.2.0-rc1", "1.2.0", -1, true},
		{"1.2.0", "1.2.0-rc1", 1, true},
		{"0.3.0-rc.1", "0.3.0-rc.2", -1, true},
		{"0.3.0-rc.10", "0.3.0-rc.2", 1, true},
		{"v0.3.0-rc.2", "0.3.0-rc.2", 0, true},
		{"0.3.0-rc.2", "0.3.1-rc.1", -1, true},
		{"0.3.0-rc.2+build.5", "0.3.0-rc.2", 0, true},
		{"0.3.0-dev.20261126193000.e56d774", "0.3.0-rc.1", -1, true},
		{"0.3.0-dev.20261126193000.e56d774", "0.3.0-dev.20261127080000.0a1b2c3", -1, true},
		{"0.3.0-dev.20261126193000.e56d774.dirty", "0.3.0-dev.20261126193000.e56d774", 1, true},
		{"0.3.0-dev.20261126193000.e56d774", "0.3.0", -1, true},
		// The stages in their order, and a development build before all of them.
		{"0.4.0-alpha.1", "0.4.0-alpha.2", -1, true},
		{"0.4.0-alpha.9", "0.4.0-beta.1", -1, true},
		{"0.4.0-beta.9", "0.4.0-rc.1", -1, true},
		{"0.4.0-rc.9", "0.4.0", -1, true},
		{"0.3.0-rc.5", "0.4.0-alpha.1", -1, true},
		{"0.4.0-dev.20261126193000.e56d774", "0.4.0-alpha.1", -1, true},
		{"0.4.0-beta.1", "0.4.0-dev.20261126193000.e56d774", 1, true},
		{"0.4.0-dev.20261126193000.e56d774", "0.4.0-dev", 1, true},
		{"0.4.0-dev", "0.4.0-alpha", -1, true},
		{"0.4.0-1", "0.4.0-dev.1", -1, true}, // a number is still before any word
		{"1.0.0-alpha", "1.0.0-alpha.1", -1, true},
		{"1.0.0-alpha.1", "1.0.0-alpha.beta", -1, true},
		{"1.0.0-1", "1.0.0-rc", -1, true},
		{"1.0.0-", "1.0.0", 0, true},
		{"1.0.0-99999999999999999999", "1.0.0-rc", -1, true}, // too long for a number: a word, and "9" sorts before "r"
		{"1.2.0+build.5", "1.2.1", -1, true},
		{"0.0.1", "0.3.0", -1, true},
		{"", "1.0.0", 0, false},
		{"1.x.0", "1.0.0", 0, false},
		{"1..2", "1.0.0", 0, false},
		{"1.2.3.4.5", "1.0.0", 0, false},
		{"-1.0", "1.0.0", 0, false},
		{"1234567890.0", "1.0.0", 0, false},
		{`"1.2.3"`, "1.2.3", 0, false},
	} {
		if c, ok := Compare(tc.a, tc.b); c != tc.c || ok != tc.ok {
			t.Errorf("Compare(%q, %q) = %d, %v; want %d, %v", tc.a, tc.b, c, ok, tc.c, tc.ok)
		}
	}
}
