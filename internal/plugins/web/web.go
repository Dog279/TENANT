package web

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"

	"tenant/internal/fsperm"
	"tenant/internal/logs/capture"
	"tenant/internal/procprotect"

	cdpbrowser "github.com/chromedp/cdproto/browser"
	"github.com/chromedp/cdproto/emulation"
	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/chromedp"
)

const stealthJS = `
Object.defineProperty(navigator, 'webdriver', {get: () => undefined});
window.chrome = window.chrome || {runtime: {}};
// Only FILL IN languages/plugins when empty (legacy headless). Modern
// Chrome already ships a real PluginArray + languages; clobbering them
// with plain arrays REGRESSES the fingerprint (a live sannysoft run
// showed our fake [1..5] failing the "is of type PluginArray" check that
// the real one passes).
if (!navigator.languages || navigator.languages.length === 0) {
  Object.defineProperty(navigator, 'languages', {get: () => ['en-US', 'en']});
}
if (!navigator.plugins || navigator.plugins.length === 0) {
  Object.defineProperty(navigator, 'plugins', {get: () => [1, 2, 3, 4, 5]});
}
const _q = navigator.permissions && navigator.permissions.query;
if (_q) {
  navigator.permissions.query = (p) =>
    p && p.name === 'notifications'
      ? Promise.resolve({state: Notification.permission})
      : _q(p);
}
`

func applyStealth(ctx context.Context) error {
	if _, product, _, ua, _, err := cdpbrowser.GetVersion().Do(ctx); err == nil {
		cleanUA, meta := consistentUA(ua, product)
		_ = emulation.SetUserAgentOverride(cleanUA).
			WithAcceptLanguage("en-US,en").
			WithPlatform(meta.Platform).
			WithUserAgentMetadata(meta).
			Do(ctx)
	}
	_, _ = page.AddScriptToEvaluateOnNewDocument(stealthJS).Do(ctx)
	return nil
}

var blockedExtensions = []string{
	".mp4", ".webm", ".ogg", ".ogv", ".mp3", ".wav", ".m4a", ".avi", ".mov",
	".woff", ".woff2", ".ttf", ".otf", ".eot",
}

func blockResources(ctx context.Context) error {
	if err := network.Enable().Do(ctx); err != nil {
		return nil
	}
	pats := make([]*network.BlockPattern, 0, len(blockedExtensions))
	for _, ext := range blockedExtensions {
		pats = append(pats, &network.BlockPattern{URLPattern: "*://*:*/*" + ext, Block: true})
	}
	_ = network.SetBlockedURLs().WithURLPatterns(pats).Do(ctx)
	return nil
}

var chromeVerRe = regexp.MustCompile(`(?:Headless)?Chrome/(\d+)(\.[\d.]+)?`)

func consistentUA(rawUA, product string) (string, *emulation.UserAgentMetadata) {
	src := rawUA
	if src == "" {
		src = product
	}
	major, full := "131", "131.0.0.0"
	if m := chromeVerRe.FindStringSubmatch(src); m != nil {
		major = m[1]
		full = major + m[2]
		if m[2] == "" {
			full = major + ".0.0.0"
		}
	}
	ua := rawUA
	if ua == "" {
		ua = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 " +
			"(KHTML, like Gecko) Chrome/" + full + " Safari/537.36"
	}
	ua = chromeVerRe.ReplaceAllString(ua, "Chrome/"+full)

	plat, platVer := "Windows", "10.0.0"
	switch runtime.GOOS {
	case "darwin":
		plat, platVer = "macOS", "14.0.0"
	case "linux":
		plat, platVer = "Linux", ""
	}
	brands := []*emulation.UserAgentBrandVersion{
		{Brand: "Not_A Brand", Version: "24"},
		{Brand: "Chromium", Version: major},
		{Brand: "Google Chrome", Version: major},
	}
	fullList := []*emulation.UserAgentBrandVersion{
		{Brand: "Not_A Brand", Version: "24.0.0.0"},
		{Brand: "Chromium", Version: full},
		{Brand: "Google Chrome", Version: full},
	}
	meta := &emulation.UserAgentMetadata{
		Brands:          brands,
		FullVersionList: fullList,
		Platform:        plat,
		PlatformVersion: platVer,
		Architecture:    "x86",
		Bitness:         "64",
		Model:           "",
		Mobile:          false,
	}
	return ua, meta
}

type Link struct {
	Text string `json:"text"`
	Href string `json:"href"`
}

type LocateResult struct {
	Found bool   `json:"found"`
	Tag   string `json:"tag"`
	Type  string `json:"type"`
	Text  string `json:"text"`
}

type browser interface {
	Navigate(ctx context.Context, url string) (title string, err error)
	Text(ctx context.Context) (string, error)
	Links(ctx context.Context) ([]Link, error)
	Find(ctx context.Context, query string) ([]string, error)
	Screenshot(ctx context.Context, path string) error
	CurrentURL(ctx context.Context) (string, error)
	Locate(ctx context.Context, locator string) (LocateResult, error)
	Click(ctx context.Context, locator string) (newURL string, err error)
	Fill(ctx context.Context, locator, value string) error
	Select(ctx context.Context, locator, option string) error
	Close() error
}

type Config struct {
	ChromePath     string
	NoSandbox      bool
	Headless       bool
	NavTimeout     time.Duration
	BraveKey       string
	TavilyKey      string
	ReaderEnabled  bool
	JinaKey        string
	PrivateNetwork []string
	ReaderObserver func(ReaderActivity) `yaml:"-"`

	BraveKeyFunc  func() string `yaml:"-"`
	TavilyKeyFunc func() string `yaml:"-"`
	JinaKeyFunc   func() string `yaml:"-"`

	Closed      func() (profileDir string, controlPort int, err error) `yaml:"-"`
	ClosedPorts []int                                                  `yaml:"-"`

	resolver    ipResolver
	dialContext func(context.Context, string, string) (net.Conn, error)
	guard       *egressGuard
}

func (c Config) braveKey() string {
	if c.BraveKeyFunc != nil {
		return c.BraveKeyFunc()
	}
	return c.BraveKey
}

func (c Config) tavilyKey() string {
	if c.TavilyKeyFunc != nil {
		return c.TavilyKeyFunc()
	}
	return c.TavilyKey
}

func (c Config) jinaKey() string {
	if c.JinaKeyFunc != nil {
		return c.JinaKeyFunc()
	}
	return c.JinaKey
}

type Session struct {
	cfg      Config
	proxy    *egressProxy
	allocCtx context.Context
	cancelA  context.CancelFunc
	tabCtx   context.Context
	cancelT  context.CancelFunc
}

func (s *Session) Config() Config { return s.cfg }

func DetectChrome(explicit string) (string, error) { return detectChrome(explicit) }

func detectChrome(explicit string) (string, error) {
	if explicit != "" {
		if _, err := os.Stat(explicit); err == nil {
			return explicit, nil
		}
		return "", fmt.Errorf("web: chrome not at %s", explicit)
	}
	var candidates []string
	switch runtime.GOOS {
	case "windows":
		candidates = []string{
			`C:\Program Files\Google\Chrome\Application\chrome.exe`,
			`C:\Program Files (x86)\Google\Chrome\Application\chrome.exe`,
			`C:\Program Files (x86)\Microsoft\Edge\Application\msedge.exe`,
		}
	case "darwin":
		candidates = []string{
			"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
			"/Applications/Chromium.app/Contents/MacOS/Chromium",
		}
	default:
		candidates = []string{
			"/usr/bin/google-chrome", "/usr/bin/chromium",
			"/usr/bin/chromium-browser", "/snap/bin/chromium",
		}
	}
	for _, c := range candidates {
		if _, err := os.Stat(c); err == nil {
			return c, nil
		}
	}
	return "", errors.New("web: no Chrome/Chromium/Edge found (set Config.ChromePath)")
}

func OuterSandbox() (kind string, ok bool) {
	exists := func(path string) bool {
		_, err := os.Stat(path)
		return err == nil
	}
	return detectOuterSandbox(runtime.GOOS, exists, os.ReadFile)
}

func detectOuterSandbox(goos string, exists func(string) bool, readFile func(string) ([]byte, error)) (string, bool) {
	if goos != "linux" {
		return "", false
	}
	for _, marker := range []struct {
		path string
		kind string
	}{
		{path: "/.dockerenv", kind: "Docker container"},
		{path: "/run/.containerenv", kind: "container"},
	} {
		if exists(marker.path) {
			return marker.kind, true
		}
	}
	if b, err := readFile("/proc/1/cgroup"); err == nil {
		cgroup := strings.ToLower(string(b))
		for _, token := range []string{"docker", "kubepods", "containerd", "libpod", "lxc"} {
			if strings.Contains(cgroup, token) {
				return token + " container", true
			}
		}
	}
	if b, err := readFile("/proc/self/uid_map"); err == nil {
		fields := strings.Fields(string(b))
		if len(fields) >= 3 {
			inside, errInside := strconv.ParseUint(fields[0], 10, 64)
			outside, errOutside := strconv.ParseUint(fields[1], 10, 64)
			length, errLength := strconv.ParseUint(fields[2], 10, 64)
			if errInside == nil && errOutside == nil && errLength == nil &&
				(inside != 0 || outside != 0 || length < uint64(^uint32(0))) {
				return "user namespace", true
			}
		}
	}
	return "", false
}

func validateNoSandboxMode(requested bool, outerDetected bool) error {
	if requested && !outerDetected {
		return errors.New("web: browser_no_sandbox requires a detected Linux container or user namespace")
	}
	return nil
}

var errChromeExit = errors.New("exit status unknown (chromedp keeps it)")

func emitNoSandboxWarning(outerKind string) {
	NoSandbox.Log(context.Background(), "outer", outerKind)
}

func execAllocatorOptions(chromePath string, cfg Config, proxyAddr string) []chromedp.ExecAllocatorOption {
	opts := append(chromedp.DefaultExecAllocatorOptions[:],
		chromedp.ExecPath(chromePath),
		chromedp.Flag("disable-gpu", true),
		chromedp.Flag("no-sandbox", cfg.NoSandbox),
		chromedp.Flag("disable-dev-shm-usage", true),
		chromedp.ProxyServer("http://"+proxyAddr),
		chromedp.Flag("proxy-bypass-list", "<-loopback>"),
		chromedp.Flag("disable-quic", true),
		chromedp.Flag("force-webrtc-ip-handling-policy", "disable_non_proxied_udp"),
		chromedp.Flag("disable-blink-features", "AutomationControlled"),
		chromedp.Flag("enable-automation", false),
		chromedp.Flag("accept-lang", "en-US,en"),
	)
	if cfg.Headless {
		return append(opts, chromedp.Flag("headless", "new"))
	}
	return append(opts, chromedp.Flag("headless", false))
}

func closedOptions(cfg Config) ([]chromedp.ExecAllocatorOption, func(), error) {
	if cfg.Closed == nil {
		return nil, func() {}, nil
	}
	dir, port, err := cfg.Closed()
	if err != nil {
		return nil, nil, fmt.Errorf("web: %w", err)
	}
	remove := func() {
		for try := 0; try < 5 && os.RemoveAll(dir) != nil; try++ {
			time.Sleep(50 * time.Millisecond)
		}
	}
	return []chromedp.ExecAllocatorOption{
		chromedp.UserDataDir(dir),
		chromedp.Flag("remote-debugging-port", strconv.Itoa(port)),
	}, remove, nil
}

func NewSession(cfg Config) (*Session, error) {
	outerKind, outerDetected := OuterSandbox()
	if err := validateNoSandboxMode(cfg.NoSandbox, outerDetected); err != nil {
		return nil, err
	}
	chromePath, err := detectChrome(cfg.ChromePath)
	if err != nil {
		return nil, err
	}
	if cfg.NoSandbox {
		emitNoSandboxWarning(outerKind)
	}
	if cfg.NavTimeout == 0 {
		cfg.NavTimeout = 60 * time.Second
	}
	guard := newEgressGuard(cfg)
	cfg.guard = guard
	proxy, err := startEgressProxy(guard)
	if err != nil {
		return nil, err
	}
	closed, removeProfile, err := closedOptions(cfg)
	if err != nil {
		_ = proxy.Close()
		return nil, err
	}
	opts := append(execAllocatorOptions(chromePath, cfg, proxy.Address()), closed...)
	life, stop := context.WithCancel(context.Background())
	chrome := capture.New(life, "browser", "child", "chrome")
	opts = append(opts, chromedp.CombinedOutput(chrome))
	if runtime.GOOS == "windows" {
		opts = append(opts, chromedp.ModifyCmdFunc(procprotect.Child))
	}
	allocCtx, cancelAlloc := chromedp.NewExecAllocator(life, opts...)
	cancelA := func() { stop(); cancelAlloc(); removeProfile() }
	tabCtx, cancelT := chromedp.NewContext(allocCtx, chromedp.WithErrorf(filteredErrorf))
	procprotect.Ordinary(func() {
		err = chromedp.Run(tabCtx,
			chromedp.ActionFunc(applyStealth),
			chromedp.ActionFunc(blockResources),
		)
	})
	if err != nil {
		cancelT()
		cancelA()
		_ = proxy.Close()
		chrome.Exited(err)
		return nil, fmt.Errorf("web: start chrome: %w", err)
	}
	pid := 0
	if p := chromedp.FromContext(tabCtx).Browser.Process(); p != nil {
		pid = p.Pid
	}
	chrome.Started("pid", pid, "headless", cfg.Headless)
	go func() {
		chromedp.FromContext(allocCtx).Allocator.Wait()
		chrome.Exited(errChromeExit)
	}()
	return &Session{
		cfg: cfg, proxy: proxy, allocCtx: allocCtx, cancelA: cancelA,
		tabCtx: tabCtx, cancelT: cancelT,
	}, nil
}

func (s *Session) Close() error {
	if s.cancelT != nil {
		s.cancelT()
		s.cancelT = nil
	}
	if s.cancelA != nil {
		s.cancelA()
		s.cancelA = nil
	}
	if s.proxy != nil {
		_ = s.proxy.Close()
		s.proxy = nil
	}
	return nil
}

type cdpBrowser struct {
	tabCtx  context.Context
	navTime time.Duration
}

func (s *Session) browser() browser {
	return &cdpBrowser{tabCtx: s.tabCtx, navTime: s.cfg.NavTimeout}
}

const navSettle = 12 * time.Second

func (b *cdpBrowser) Navigate(ctx context.Context, url string) (string, error) {
	var (
		title string
		err   error
	)
	for attempt := 0; attempt < 2; attempt++ {
		if attempt > 0 {
			select {
			case <-time.After(700 * time.Millisecond):
			case <-ctx.Done():
				return "", err
			}
		}
		title, err = b.navigateOnce(ctx, url)
		if err == nil || ctx.Err() != nil || isDeadlineErr(err) {
			return title, err
		}
	}
	return "", err
}

func (b *cdpBrowser) navigateOnce(ctx context.Context, url string) (string, error) {
	rctx, cancel := context.WithTimeout(mergeCtx(ctx, b.tabCtx), b.navTime)
	defer cancel()

	settle := navSettle
	if b.navTime < settle {
		settle = b.navTime
	}
	navCtx, navCancel := context.WithTimeout(rctx, settle)
	nerr := chromedp.Run(navCtx, chromedp.Navigate(url))
	navCancel()
	if nerr != nil && !isDeadlineErr(nerr) && rctx.Err() == nil {
		return "", fmt.Errorf("web: navigate %s: %w", url, nerr)
	}

	var title string
	werr := chromedp.Run(rctx,
		chromedp.WaitReady("body", chromedp.ByQuery),
		chromedp.Title(&title),
	)
	if werr == nil {
		return title, nil
	}
	if isDeadlineErr(werr) {
		rec, rcancel := context.WithTimeout(b.tabCtx, 5*time.Second)
		defer rcancel()
		if terr := chromedp.Run(rec, chromedp.Title(&title)); terr == nil && strings.TrimSpace(title) != "" {
			return title, nil
		}
	}
	return "", fmt.Errorf("web: navigate %s: %w", url, werr)
}

func isDeadlineErr(err error) bool {
	return err != nil && (errors.Is(err, context.DeadlineExceeded) ||
		strings.Contains(err.Error(), "deadline exceeded"))
}

func (b *cdpBrowser) Text(ctx context.Context) (string, error) {
	rctx, cancel := context.WithTimeout(mergeCtx(ctx, b.tabCtx), b.navTime)
	defer cancel()
	var txt string
	if err := chromedp.Run(rctx,
		chromedp.Evaluate(`document.body ? document.body.innerText : ""`, &txt),
	); err != nil {
		return "", fmt.Errorf("web: read text: %w", err)
	}
	return txt, nil
}

func (b *cdpBrowser) Links(ctx context.Context) ([]Link, error) {
	rctx, cancel := context.WithTimeout(mergeCtx(ctx, b.tabCtx), b.navTime)
	defer cancel()
	var links []Link
	js := `[...document.querySelectorAll('a[href]')].slice(0,200).map(a=>({text:(a.innerText||'').trim().slice(0,120),href:a.href}))`
	if err := chromedp.Run(rctx, chromedp.Evaluate(js, &links)); err != nil {
		return nil, fmt.Errorf("web: links: %w", err)
	}
	return links, nil
}

func (b *cdpBrowser) Find(ctx context.Context, query string) ([]string, error) {
	rctx, cancel := context.WithTimeout(mergeCtx(ctx, b.tabCtx), b.navTime)
	defer cancel()
	var matches []string
	js := fmt.Sprintf(`(()=>{const q=%q.toLowerCase();
	  return [...document.querySelectorAll('body *')]
	    .filter(e=>e.children.length===0 && e.innerText && e.innerText.toLowerCase().includes(q))
	    .slice(0,30).map(e=>e.innerText.trim().slice(0,200));})()`, query)
	if err := chromedp.Run(rctx, chromedp.Evaluate(js, &matches)); err != nil {
		return nil, fmt.Errorf("web: find %q: %w", query, err)
	}
	return matches, nil
}

func (b *cdpBrowser) Screenshot(ctx context.Context, path string) error {
	rctx, cancel := context.WithTimeout(mergeCtx(ctx, b.tabCtx), b.navTime)
	defer cancel()
	var buf []byte
	if err := chromedp.Run(rctx, chromedp.FullScreenshot(&buf, 80)); err != nil {
		return fmt.Errorf("web: screenshot: %w", err)
	}
	if err := fsperm.WriteFile(path, buf); err != nil {
		return fmt.Errorf("web: write screenshot %s: %w", path, err)
	}
	return nil
}

func (b *cdpBrowser) CurrentURL(ctx context.Context) (string, error) {
	rctx, cancel := context.WithTimeout(mergeCtx(ctx, b.tabCtx), b.navTime)
	defer cancel()
	var u string
	if err := chromedp.Run(rctx, chromedp.Location(&u)); err != nil {
		return "", fmt.Errorf("web: current url: %w", err)
	}
	return u, nil
}

const jsResolve = `(loc => {
  let el=null;
  try { el=document.querySelector(loc); } catch(e){}
  if(!el){
    const c=[...document.querySelectorAll('a,button,input,select,textarea,[role=button],[onclick]')];
    const L=String(loc).trim().toLowerCase();
    const t=e=>((e.innerText||e.value||e.getAttribute&&e.getAttribute('aria-label')||e.placeholder||'').trim().toLowerCase());
    el = c.find(e=>t(e)===L) || c.find(e=>t(e).includes(L));
  }
  window.__tnEl = el;
  if(!el) return {found:false};
  return {found:true, tag:el.tagName.toLowerCase(), type:(el.type||''),
    text:((el.innerText||el.value||(el.getAttribute&&el.getAttribute('aria-label'))||el.placeholder||'').trim().slice(0,160))};
})`

func (b *cdpBrowser) Locate(ctx context.Context, locator string) (LocateResult, error) {
	rctx, cancel := context.WithTimeout(mergeCtx(ctx, b.tabCtx), b.navTime)
	defer cancel()
	var res LocateResult
	js := fmt.Sprintf("(%s)(%q)", jsResolve, locator)
	if err := chromedp.Run(rctx, chromedp.Evaluate(js, &res)); err != nil {
		return LocateResult{}, fmt.Errorf("web: locate %q: %w", locator, err)
	}
	return res, nil
}

func (b *cdpBrowser) Click(ctx context.Context, locator string) (string, error) {
	rctx, cancel := context.WithTimeout(mergeCtx(ctx, b.tabCtx), b.navTime)
	defer cancel()
	var ok struct {
		Found bool `json:"found"`
	}
	clickJS := fmt.Sprintf(`(()=>{(%s)(%q);
	  if(!window.__tnEl) return {found:false};
	  window.__tnEl.scrollIntoView({block:'center'});
	  window.__tnEl.click();
	  return {found:true};})()`, jsResolve, locator)
	if err := chromedp.Run(rctx, chromedp.Evaluate(clickJS, &ok)); err != nil {
		return "", fmt.Errorf("web: click %q: %w", locator, err)
	}
	if !ok.Found {
		return "", fmt.Errorf("web: click: no element matched %q", locator)
	}
	var u string
	_ = chromedp.Run(rctx,
		chromedp.Sleep(1200*time.Millisecond),
		chromedp.Location(&u),
	)
	return u, nil
}

func (b *cdpBrowser) Fill(ctx context.Context, locator, value string) error {
	rctx, cancel := context.WithTimeout(mergeCtx(ctx, b.tabCtx), b.navTime)
	defer cancel()
	var ok struct {
		Found bool `json:"found"`
	}
	js := fmt.Sprintf(`(()=>{(%s)(%q);
	  const el=window.__tnEl;
	  if(!el) return {found:false};
	  el.focus();
	  el.value=%q;
	  el.dispatchEvent(new Event('input',{bubbles:true}));
	  el.dispatchEvent(new Event('change',{bubbles:true}));
	  return {found:true};})()`, jsResolve, locator, value)
	if err := chromedp.Run(rctx, chromedp.Evaluate(js, &ok)); err != nil {
		return fmt.Errorf("web: fill %q: %w", locator, err)
	}
	if !ok.Found {
		return fmt.Errorf("web: fill: no input matched %q", locator)
	}
	return nil
}

func (b *cdpBrowser) Select(ctx context.Context, locator, option string) error {
	rctx, cancel := context.WithTimeout(mergeCtx(ctx, b.tabCtx), b.navTime)
	defer cancel()
	var r struct {
		Found bool `json:"found"`
		Set   bool `json:"set"`
	}
	js := fmt.Sprintf(`(()=>{(%s)(%q);
	  const el=window.__tnEl;
	  if(!el||el.tagName.toLowerCase()!=='select') return {found:false};
	  const want=%q.trim().toLowerCase();
	  let set=false;
	  for(const o of el.options){
	    if(o.value.toLowerCase()===want || o.text.trim().toLowerCase()===want){
	      el.value=o.value; set=true; break;
	    }
	  }
	  if(set) el.dispatchEvent(new Event('change',{bubbles:true}));
	  return {found:true, set:set};})()`, jsResolve, locator, option)
	if err := chromedp.Run(rctx, chromedp.Evaluate(js, &r)); err != nil {
		return fmt.Errorf("web: select %q: %w", locator, err)
	}
	if !r.Found {
		return fmt.Errorf("web: select: %q is not a <select> element", locator)
	}
	if !r.Set {
		return fmt.Errorf("web: select: no option %q in %q", option, locator)
	}
	return nil
}

func (b *cdpBrowser) Close() error { return nil }

func filteredErrorf(format string, args ...any) {
	if strings.Contains(format, "unhandled") && strings.Contains(format, "event") {
		return
	}
	DevToolsError.Log(context.Background(), "err", fmt.Sprintf(format, args...))
}

func mergeCtx(caller, tab context.Context) context.Context {
	merged, cancel := context.WithCancel(tab)
	go func() {
		select {
		case <-caller.Done():
			cancel()
		case <-merged.Done():
		}
	}()
	return merged
}
