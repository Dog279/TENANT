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

type Release struct {
	Tag    string
	Assets map[string]string
}

const defaultAPIBase = "https://api.github.com"

func Latest(ctx context.Context, client *http.Client, apiBase, repo, token string) (Release, error) {
	return getRelease(ctx, client, apiBase, "/repos/"+repo+"/releases/latest", token)
}

func ByTag(ctx context.Context, client *http.Client, apiBase, repo, tag, token string) (Release, error) {
	return getRelease(ctx, client, apiBase, "/repos/"+repo+"/releases/tags/"+tag, token)
}

func Newest(ctx context.Context, client *http.Client, apiBase, repo, token string, floor int) (Release, error) {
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

type Offer struct {
	Stage   int
	Release Release
	Found   bool
}

func Offers(ctx context.Context, client *http.Client, apiBase, repo, token string) ([]Offer, error) {
	var docs []releaseDoc
	if err := getJSON(ctx, client, apiBase, "/repos/"+repo+"/releases", token, &docs); err != nil {
		return nil, err
	}
	latest, err := Latest(ctx, client, apiBase, repo, token)
	have := err == nil && latest.Tag != ""
	if !have {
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

const DownloadBase = "https://github.com"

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

func Pre(v string) bool {
	_, pre, ok := numbers(v)
	return ok && pre != ""
}

const (
	StageOther = iota
	StageAlpha
	StageBeta
	StageRC
	StageRelease
)

var stageNames = map[int]string{StageRelease: "stable", StageRC: "rc", StageBeta: "beta", StageAlpha: "alpha"}

func StageName(stage int) string { return stageNames[stage] }

func StageByName(name string) (int, bool) {
	for stage, n := range stageNames {
		if n == strings.ToLower(strings.TrimSpace(name)) {
			return stage, true
		}
	}
	return StageOther, false
}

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
	if err := json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(v); err != nil {
		return fmt.Errorf("github: GET %s: %w", path, err)
	}
	return nil
}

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

func VersionOf(tag string) string { return strings.TrimPrefix(tag, "v") }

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
		case xnum != ynum:
			if xnum {
				return -1
			}
			return 1
		case as[i] != bs[i]:
			switch {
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

func preNumber(s string) (int64, bool) {
	if len(s) == 0 || len(s) > 18 || strings.Trim(s, "0123456789") != "" {
		return 0, false
	}
	n, err := strconv.ParseInt(s, 10, 64)
	return n, err == nil
}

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
