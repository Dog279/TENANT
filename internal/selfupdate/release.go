// Package selfupdate is the machinery under `tenant update` (TEN-500): find a
// release on GitHub, fetch its archive and checksums, verify them, take the
// binary out, and swap it into place with no instant at which the installed
// `tenant` is missing. It is stdlib only and a leaf: it knows nothing about
// the command, the service manager or the data directory, so cmd/tenant
// sequences these steps (back up, confirm, restart, health-check) and serve's
// daily check shares Latest without pulling anything else in.
package selfupdate

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Release is one GitHub release: its tag and, per asset name, the asset's API
// URL (the `url` field, not browser_download_url). Fetched with
// Accept: application/octet-stream the API URL serves public and private
// repositories alike, which browser_download_url does not.
type Release struct {
	Tag    string
	Assets map[string]string
}

// defaultAPIBase is used when apiBase is empty; tests pass an httptest URL.
const defaultAPIBase = "https://api.github.com"

// Latest resolves repo's latest release. GitHub's "latest" skips prereleases
// and drafts, so a release candidate is reached through ByTag or Newest.
func Latest(ctx context.Context, client *http.Client, apiBase, repo, token string) (Release, error) {
	return getRelease(ctx, client, apiBase, "/repos/"+repo+"/releases/latest", token)
}

// ByTag resolves the release tagged tag, "v" included.
func ByTag(ctx context.Context, client *http.Client, apiBase, repo, tag, token string) (Release, error) {
	return getRelease(ctx, client, apiBase, "/repos/"+repo+"/releases/tags/"+tag, token)
}

// Newest resolves the release with the highest version (Compare) among those
// of repo's releases that are at least as finished as floor (Stage): what a
// computer that itself runs a prerelease of that stage updates to. On a
// release candidate that is candidates and releases; on a beta, betas too; on
// an alpha, everything. So a computer is never moved to a less finished stage
// than the one it runs, such as from a candidate of one version onto an alpha
// of the next. A release sorts above its own prereleases, so the last one's
// next version is the release. Drafts, and tags that are not versions, are
// passed over.
func Newest(ctx context.Context, client *http.Client, apiBase, repo, token string, floor int) (Release, error) {
	// ponytail: one page, GitHub's 30 most recently made. The highest version
	// is among them unless 30 releases were made after it; page through when a
	// repository can do that.
	path := "/repos/" + repo + "/releases"
	var docs []releaseDoc
	if err := getJSON(ctx, client, apiBase, path, token, &docs); err != nil {
		return Release{}, err
	}
	rel, ok := newestOf(docs, floor)
	if !ok {
		return Release{}, fmt.Errorf("github: %s: no release with a version for a tag, at the stage asked for", path)
	}
	return rel, nil
}

// newestOf is the highest version among docs that is at least as finished
// as floor, drafts and tags that are not versions passed over.
func newestOf(docs []releaseDoc, floor int) (Release, bool) {
	best := -1
	for i, d := range docs {
		if _, ok := Compare(d.Tag, d.Tag); d.Draft || !ok || Stage(d.Tag) < floor {
			continue
		}
		if best < 0 {
			best = i
		} else if c, _ := Compare(d.Tag, docs[best].Tag); c > 0 {
			best = i
		}
	}
	if best < 0 {
		return Release{}, false
	}
	return docs[best].release(), true
}

// Offer is what a computer that follows one stage would update to (Offers).
type Offer struct {
	Stage   int     // StageRelease, StageRC, StageBeta or StageAlpha
	Release Release // the newest version at least as finished as Stage
	Found   bool    // false: nothing is published at that stage or a more finished one
}

// Offers is what there is to update to, for each of the four stages a
// computer can follow, the most finished first. For StageRelease that is
// GitHub's latest release. For a prerelease stage it is the newest version
// at least as finished as the stage, as Newest finds it, or the latest
// release when that is the later version: it can lie beyond the page of
// releases that Newest reads.
func Offers(ctx context.Context, client *http.Client, apiBase, repo, token string) ([]Offer, error) {
	var docs []releaseDoc
	if err := getJSON(ctx, client, apiBase, "/repos/"+repo+"/releases", token, &docs); err != nil {
		return nil, err
	}
	latest, err := Latest(ctx, client, apiBase, repo, token)
	have := err == nil && latest.Tag != ""
	if !have { // a repository with no release yet, or one GitHub names none of as latest
		latest, have = newestOf(docs, StageRelease)
	}
	out := []Offer{{Stage: StageRelease, Release: latest, Found: have}}
	for _, floor := range []int{StageRC, StageBeta, StageAlpha} {
		rel, ok := newestOf(docs, floor)
		if c, comparable := Compare(latest.Tag, rel.Tag); have && (!ok || comparable && c > 0) {
			rel, ok = latest, true
		}
		out = append(out, Offer{Stage: floor, Release: rel, Found: ok})
	}
	return out, nil
}

// DownloadBase is where a repository publishes its releases' files for
// anyone to fetch: <base>/<owner>/<name>/releases/download/<tag>/<file>.
const DownloadBase = "https://github.com"

// PublishedChecksums fetches the checksums.txt of repo's release tag from
// where the repository publishes it (base; "" is DownloadBase): with no token
// and outside the API and its rate limit, so every machine of a fleet behind
// one address can ask. It is the repository's own word on what that release's
// archives hash to, for a computer that was handed one and can check no
// signature. The address and every redirect are HTTPS, and no more than
// MaxChecksums is read. repo and tag go into the address as they are: the
// caller has checked their form.
func PublishedChecksums(ctx context.Context, client *http.Client, base, repo, tag string) ([]byte, error) {
	if base == "" {
		base = DownloadBase
	}
	addr := strings.TrimSuffix(base, "/") + "/" + repo + "/releases/download/" + tag + "/checksums.txt"
	if !strings.HasPrefix(addr, "https://") {
		return nil, fmt.Errorf("fetch %s: not an https address", addr)
	}
	c := &http.Client{Timeout: time.Minute}
	if client != nil {
		cp := *client
		c = &cp
	}
	// GitHub answers with a redirect to its storage. A redirect that leaves
	// HTTPS would hand the answer to anyone on the path.
	c.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		switch {
		case req.URL.Scheme != "https":
			return fmt.Errorf("redirected to %s, which is not https", req.URL.Host)
		case len(via) >= 5:
			return errors.New("redirected too many times")
		}
		return nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, addr, nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusNotFound:
		return nil, fmt.Errorf("%s publishes no checksums.txt for a release %s", repo, tag)
	case resp.StatusCode != http.StatusOK:
		return nil, fmt.Errorf("fetch %s: %s", addr, resp.Status)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, MaxChecksums+1))
	switch {
	case err != nil:
		return nil, fmt.Errorf("fetch %s: %w", addr, err)
	case len(b) > MaxChecksums:
		return nil, fmt.Errorf("fetch %s: more than %d bytes, which is no checksums.txt", addr, MaxChecksums)
	}
	return b, nil
}

// Pre reports whether v is a prerelease ("1.2.0-rc.1"): a version with a
// part after "-". Build metadata after "+" does not make one.
func Pre(v string) bool {
	_, pre, ok := numbers(v)
	return ok && pre != ""
}

// How finished a version says it is, least first (Stage). A prerelease's
// stage is its first word: 0.4.0-alpha.1, 0.4.0-beta.1, 0.4.0-rc.1.
const (
	StageOther   = iota // a prerelease under any other word, or not a version
	StageAlpha          // new work, which may be broken
	StageBeta           // has been through an update round on real machines
	StageRC             // a release candidate: meant to ship as it is
	StageRelease        // a release
)

// stageNames are the stages by the names an operator picks one by.
var stageNames = map[int]string{StageRelease: "stable", StageRC: "rc", StageBeta: "beta", StageAlpha: "alpha"}

// StageName is the name of a stage a computer can follow: stable, rc, beta
// or alpha. "" for StageOther.
func StageName(stage int) string { return stageNames[stage] }

// StageByName is the stage called name (stable, rc, beta, alpha).
func StageByName(name string) (int, bool) {
	for stage, n := range stageNames {
		if n == strings.ToLower(strings.TrimSpace(name)) {
			return stage, true
		}
	}
	return StageOther, false
}

// Stage is the stage of version v ("v" allowed).
func Stage(v string) int {
	_, pre, ok := numbers(v)
	if !ok {
		return StageOther
	}
	switch word, _, _ := strings.Cut(pre, "."); word {
	case "":
		return StageRelease
	case "rc":
		return StageRC
	case "beta":
		return StageBeta
	case "alpha":
		return StageAlpha
	}
	return StageOther
}

// releaseDoc is a release as the GitHub API writes it.
type releaseDoc struct {
	Tag    string `json:"tag_name"`
	Draft  bool   `json:"draft"`
	Assets []struct {
		Name string `json:"name"`
		URL  string `json:"url"`
	} `json:"assets"`
}

func (d releaseDoc) release() Release {
	r := Release{Tag: d.Tag, Assets: make(map[string]string, len(d.Assets))}
	for _, a := range d.Assets {
		r.Assets[a.Name] = a.URL
	}
	return r
}

func getRelease(ctx context.Context, client *http.Client, apiBase, path, token string) (Release, error) {
	var doc releaseDoc
	if err := getJSON(ctx, client, apiBase, path, token, &doc); err != nil {
		return Release{}, err
	}
	return doc.release(), nil
}

// getJSON reads the API's answer to GET path into v.
func getJSON(ctx context.Context, client *http.Client, apiBase, path, token string, v any) error {
	if apiBase == "" {
		apiBase = defaultAPIBase
	}
	resp, err := get(ctx, client, apiBase+path, token, "application/vnd.github+json")
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	limited := resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusTooManyRequests
	switch {
	case resp.StatusCode == http.StatusNotFound:
		// A private repository answers 404, not 401, to a request without a token.
		return fmt.Errorf("github: %s: no such release (a private repository needs a token)", path)
	case limited && resp.Header.Get("X-RateLimit-Remaining") == "0":
		when := "soon"
		if n, err := strconv.ParseInt(resp.Header.Get("X-RateLimit-Reset"), 10, 64); err == nil {
			when = "in " + time.Until(time.Unix(n, 0)).Round(time.Minute).String()
		}
		return fmt.Errorf("github: rate limit exhausted, it resets %s (a token raises the limit)", when)
	case resp.StatusCode != http.StatusOK:
		return fmt.Errorf("github: GET %s: %s", path, resp.Status)
	}
	// A release document is kilobytes, a page of them a megabyte or so; the
	// bound keeps a wrong endpoint from being read forever. A page cut off by
	// it does not parse, so nothing is chosen from half a list.
	if err := json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(v); err != nil {
		return fmt.Errorf("github: GET %s: %w", path, err)
	}
	return nil
}

// get issues one GET with GitHub's headers; a nil client is the default one.
func get(ctx context.Context, client *http.Client, url, token, accept string) (*http.Response, error) {
	if client == nil {
		client = http.DefaultClient
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", accept)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	return client.Do(req)
}

// VersionOf is a tag without its leading "v": "v0.3.0" is version "0.3.0",
// the form version.Version holds.
func VersionOf(tag string) string { return strings.TrimPrefix(tag, "v") }

// Compare orders two versions ("1.2.3", a leading "v" allowed) the way
// semantic versioning does: -1, 0 or 1. Their dotted numbers decide first.
// With the same numbers, a pre-release ("1.2.0-rc.1") comes before the
// release it leads to ("1.2.0"), and two pre-releases go by their parts
// between the dots: a number before a word, numbers by value, words in ASCII
// order, and the shorter first when it is the start of the longer. So
// 0.4.0-alpha.1 < 0.4.0-alpha.2 < 0.4.0-beta.1 < 0.4.0-rc.1 < 0.4.0. One
// word is out of its ASCII place: "dev", the mark of a development build
// (scripts/devbuild), comes before every other word, so that every tagged
// prerelease of the same numbers, an alpha too, is a later version than a
// build and updates over it. Build metadata after "+" is ignored. ok is
// false when either is not a version of that form.
func Compare(a, b string) (c int, ok bool) {
	pa, prea, oka := numbers(a)
	pb, preb, okb := numbers(b)
	if !oka || !okb {
		return 0, false
	}
	for i := 0; i < max(len(pa), len(pb)); i++ {
		var x, y int
		if i < len(pa) {
			x = pa[i]
		}
		if i < len(pb) {
			y = pb[i]
		}
		if x != y {
			return cmp.Compare(x, y), true
		}
	}
	return comparePre(prea, preb), true
}

// comparePre orders what follows the "-" of two versions whose numbers are
// equal. No pre-release at all is the release itself, the later of the two.
func comparePre(a, b string) int {
	switch {
	case a == b:
		return 0
	case a == "":
		return 1
	case b == "":
		return -1
	}
	as, bs := strings.Split(a, "."), strings.Split(b, ".")
	for i := 0; i < min(len(as), len(bs)); i++ {
		x, xnum := preNumber(as[i])
		y, ynum := preNumber(bs[i])
		switch {
		case xnum && ynum:
			if x != y {
				return cmp.Compare(x, y)
			}
		case xnum != ynum: // a number comes before a word
			if xnum {
				return -1
			}
			return 1
		case as[i] != bs[i]:
			switch { // "dev" before every other word (Compare)
			case as[i] == "dev":
				return -1
			case bs[i] == "dev":
				return 1
			}
			return strings.Compare(as[i], bs[i])
		}
	}
	return cmp.Compare(len(as), len(bs))
}

// preNumber reads one part of a pre-release as a number: digits only, and
// few enough to hold (a timestamp is 14).
func preNumber(s string) (int64, bool) {
	if len(s) == 0 || len(s) > 18 || strings.Trim(s, "0123456789") != "" {
		return 0, false
	}
	n, err := strconv.ParseInt(s, 10, 64)
	return n, err == nil
}

// numbers splits a version into its dotted numbers and its pre-release, the
// text after the first "-" with any build metadata cut off.
func numbers(v string) (nums []int, pre string, ok bool) {
	v = strings.TrimPrefix(v, "v")
	v, _, _ = strings.Cut(v, "+")
	v, pre, _ = strings.Cut(v, "-")
	var out []int
	for _, f := range strings.Split(v, ".") {
		n, err := strconv.Atoi(f)
		if err != nil || n < 0 || len(f) > 9 {
			return nil, "", false
		}
		out = append(out, n)
	}
	return out, pre, len(out) > 0 && len(out) <= 4
}

// AssetName is the archive GoReleaser publishes for one target, mirroring
// the name_template in .goreleaser.yaml: tenant_<version>_<os>_<arch>.tar.gz,
// .zip on Windows, with amd64 and arm64 spelled x86_64 and aarch64.
func AssetName(version, goos, goarch string) string {
	arch := goarch
	switch goarch {
	case "amd64":
		arch = "x86_64"
	case "arm64":
		arch = "aarch64"
	}
	ext := ".tar.gz"
	if goos == "windows" {
		ext = ".zip"
	}
	return "tenant_" + version + "_" + goos + "_" + arch + ext
}

// ParseAssetName reads an archive's name back: the version, system and
// processor that AssetName makes it from. ok is false for any other name, a
// .zip that is not Windows's and a .tar.gz that is among them. It is how a
// build handed to `tenant fleet update --build` says what it is.
func ParseAssetName(name string) (version, goos, goarch string, ok bool) {
	rest, found := strings.CutPrefix(name, "tenant_")
	if !found {
		return "", "", "", false
	}
	if r, zip := strings.CutSuffix(rest, ".zip"); zip {
		rest = r
	} else if rest, found = strings.CutSuffix(rest, ".tar.gz"); !found {
		return "", "", "", false
	}
	if r, is := strings.CutSuffix(rest, "_x86_64"); is {
		rest, goarch = r, "amd64"
	} else if r, is := strings.CutSuffix(rest, "_aarch64"); is {
		rest, goarch = r, "arm64"
	} else {
		return "", "", "", false
	}
	i := strings.LastIndexByte(rest, '_')
	if i <= 0 || i == len(rest)-1 {
		return "", "", "", false
	}
	version, goos = rest[:i], rest[i+1:]
	if AssetName(version, goos, goarch) != name {
		return "", "", "", false
	}
	return version, goos, goarch, true
}

// Download fetches one release asset by its API URL into dest, streamed
// through a temporary file beside dest, so dest is either absent or complete.
// GitHub answers the API URL with a redirect to a signed storage URL; the
// client follows it and, because the host changes, drops the bearer that
// storage would reject.
func Download(ctx context.Context, client *http.Client, url, token, dest string) error {
	resp, err := get(ctx, client, url, token, "application/octet-stream")
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("download %s: %s", url, resp.Status)
	}
	return writeAtomic(dest, 0o600, resp.Body)
}

// writeAtomic streams r into a temporary file beside dest, syncs it and
// renames it over dest: a reader of dest sees the old file or the whole new
// one, never a torn one, and a stop mid-write leaves only a .*.part file.
// The sync makes the bytes durable before the rename makes them visible; the
// binary that becomes `tenant` must never be a zero-length file.
func writeAtomic(dest string, mode os.FileMode, r io.Reader) (err error) {
	f, err := os.CreateTemp(filepath.Dir(dest), "."+filepath.Base(dest)+".*.part")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer func() {
		if err != nil {
			_ = f.Close()
			_ = os.Remove(tmp)
		}
	}()
	if _, err = io.Copy(f, r); err != nil {
		return err
	}
	if err = f.Sync(); err != nil {
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	if err = os.Chmod(tmp, mode); err != nil {
		return err
	}
	return os.Rename(tmp, dest)
}
