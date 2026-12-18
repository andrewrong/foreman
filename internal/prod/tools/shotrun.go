package tools

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/fetch"
	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/cdproto/runtime"
	"github.com/chromedp/chromedp"
)

const (
	shotHeightMax = 10000           // CSS px; a taller page is cut here
	shotIdleWait  = 3 * time.Second // how long to wait for the network to go quiet after load
)

// ErrNoBrowser is returned when no headless browser can be found (D-503).
var ErrNoBrowser = errors.New("no headless browser found")

// FindBrowser locates the browser: explicit (FOREMAN_BROWSER) wins, then the
// Playwright cache's headless shell under cacheDir/ms-playwright (what the web
// uicheck installs), then chrome-headless-shell, chromium or chrome on PATH.
func FindBrowser(explicit, cacheDir string) (string, error) {
	if explicit != "" {
		if fi, err := os.Stat(explicit); err == nil && !fi.IsDir() {
			return explicit, nil
		}
		return "", fmt.Errorf("%w: FOREMAN_BROWSER=%s does not exist", ErrNoBrowser, explicit)
	}
	if cacheDir != "" {
		var found []string
		for _, pat := range []string{"chrome-headless-shell*/chrome-headless-shell", "*/headless_shell"} {
			m, _ := filepath.Glob(filepath.Join(cacheDir, "ms-playwright", "chromium_headless_shell-*", pat))
			found = append(found, m...)
		}
		sort.Sort(sort.Reverse(sort.StringSlice(found)))
		if len(found) > 0 {
			return found[0], nil
		}
	}
	for _, name := range []string{"chrome-headless-shell", "chromium", "chromium-browser", "google-chrome", "chrome"} {
		if p, err := exec.LookPath(name); err == nil {
			return p, nil
		}
	}
	return "", fmt.Errorf("%w: install chrome-headless-shell for the user that runs foremand "+
		"(`npx playwright install chromium-headless-shell` puts it in <user cache dir>/ms-playwright/chromium_headless_shell-*/, "+
		"which is searched), or set FOREMAN_BROWSER in foremand's environment to a chrome-headless-shell, chromium or chrome binary", ErrNoBrowser)
}

// runBrowser is the real Shot: find the browser, then capture.
func (b *Broker) runBrowser(ctx context.Context, spec ShotSpec) (ShotResult, error) {
	bin, err := FindBrowser(b.BrowserPath, b.BrowserCache)
	if err != nil {
		return ShotResult{}, err
	}
	if b.noSandbox.Load() || b.hostRefusesSandbox() {
		return b.capture(ctx, bin, spec, true)
	}
	res, err := b.capture(ctx, bin, spec, false)
	switch {
	case err != nil && strings.Contains(err.Error(), "No usable sandbox"):
		// The kernel refuses the browser's own sandbox. The page is a
		// registered loopback target that the Fetch gate keeps read-only, so
		// run once more without it, and remember it: the failed start costs
		// seconds of the budget on a loaded host.
		b.noSandbox.Store(true)
		return b.capture(ctx, bin, spec, true)
	case err != nil && startedWithoutReason(err):
		// The browser died at start and chromedp caught none of its stderr
		// (a loaded host lets the process exit before the pipe is read; seen
		// on a container whose seccomp refuses user namespaces). Without a
		// reason the sandbox is the likeliest one, so try once without it,
		// and remember it only if that start works (D-508).
		res, err2 := b.capture(ctx, bin, spec, true)
		if err2 == nil {
			b.noSandbox.Store(true)
		}
		return res, err2
	}
	return res, err
}

// startedWithoutReason reports a browser start failure that carries no
// browser output after "chrome failed to start:".
func startedWithoutReason(err error) bool {
	_, rest, ok := strings.Cut(err.Error(), "chrome failed to start:")
	return ok && strings.TrimSpace(rest) == ""
}

func (b *Broker) hostRefusesSandbox() bool {
	if b.UserNSRefused != nil {
		return b.UserNSRefused()
	}
	return userNSRefused(readProc)
}

func readProc(path string) string {
	data, _ := os.ReadFile(path)
	return string(data)
}

// userNSRefused reports a Linux host whose sysctls leave a browser without
// unprivileged user namespaces, which its sandbox needs (Ubuntu 23.10+ with
// AppArmor's restriction, Debian's switch, or none allowed at all).
func userNSRefused(read func(path string) string) bool {
	val := func(path string) string { return strings.TrimSpace(read(path)) }
	return val("/proc/sys/kernel/apparmor_restrict_unprivileged_userns") == "1" ||
		val("/proc/sys/kernel/unprivileged_userns_clone") == "0" ||
		val("/proc/sys/user/max_user_namespaces") == "0"
}

// pageLog collects what the page did, from the browser's event goroutine and
// the request-gating goroutines.
type pageLog struct {
	mu       sync.Mutex
	status   int
	console  []string
	failed   []string
	urls     map[network.RequestID]string
	mainSeen bool
}

func (l *pageLog) addConsole(s string) { l.mu.Lock(); l.console = append(l.console, s); l.mu.Unlock() }
func (l *pageLog) addFailed(s string)  { l.mu.Lock(); l.failed = append(l.failed, s); l.mu.Unlock() }

// allow decides whether the page may make this request: a GET to the target's
// own host and port, and no document load other than the page itself (or a
// redirect of it), so nothing is submitted and nothing navigates away.
func (l *pageLog) allow(host string, e *fetch.EventRequestPaused) (bool, string) {
	u, err := url.Parse(e.Request.URL)
	switch {
	case err != nil || u.Host != host:
		return false, "another host"
	case e.Request.Method != "GET":
		return false, "not a GET"
	case e.ResourceType == network.ResourceTypeDocument:
		l.mu.Lock()
		defer l.mu.Unlock()
		if !l.mainSeen || e.RedirectedRequestID != "" {
			l.mainSeen = true
			return true, ""
		}
		return false, "navigation"
	}
	return true, ""
}

// leanBrowserFlags keeps the browser to as few processes as the page needs
// (D-508). A start is a race for CPU on a loaded host: each extra process
// (the GPU process, the zygote) is another start-up that has to be scheduled
// before the DevTools socket opens, and under a loaded CI shard that start-up
// alone ran past the 20 s budget.
func leanBrowserFlags(noSandbox bool) []chromedp.ExecAllocatorOption {
	opts := []chromedp.ExecAllocatorOption{
		chromedp.Flag("in-process-gpu", true),
		chromedp.Flag("disable-software-rasterizer", true),
	}
	if noSandbox { // the zygote only exists to feed the sandbox
		opts = append(opts, chromedp.Flag("no-zygote", true))
	}
	return opts
}

// capture loads spec.URL in a headless browser and takes a full-page PNG
// (cut at shotHeightMax). The page is only read (D-503).
func (b *Broker) capture(ctx context.Context, bin string, spec ShotSpec, noSandbox bool) (ShotResult, error) {
	u, err := url.Parse(spec.URL)
	if err != nil {
		return ShotResult{}, errors.New("invalid url")
	}
	opts := append([]chromedp.ExecAllocatorOption{}, chromedp.DefaultExecAllocatorOptions[:]...)
	opts = append(opts, chromedp.ExecPath(bin), chromedp.Flag("disable-gpu", true))
	opts = append(opts, leanBrowserFlags(noSandbox)...)
	opts = append(opts, chromedp.WSURLReadTimeout(shotStartTimeout))
	if noSandbox {
		opts = append(opts, chromedp.NoSandbox)
	}
	actx, cancelA := chromedp.NewExecAllocator(ctx, opts...)
	defer cancelA()
	// chromedp also dials the DevTools socket on its own 10 s limit, which a
	// starved host overruns after the browser printed its URL (D-508).
	cctx, cancelC := chromedp.NewContext(actx, chromedp.WithBrowserOption(chromedp.WithDialTimeout(shotStartTimeout)))
	defer cancelC()

	l := &pageLog{urls: map[network.RequestID]string{}}
	idle := make(chan struct{}, 1)
	chromedp.ListenTarget(cctx, func(ev any) {
		switch e := ev.(type) {
		case *fetch.EventRequestPaused:
			go l.gate(cctx, u.Host, e)
		case *runtime.EventConsoleAPICalled:
			if e.Type == runtime.APITypeError || e.Type == runtime.APITypeAssert {
				l.addConsole(consoleText(e))
			}
		case *runtime.EventExceptionThrown:
			l.addConsole("uncaught: " + exceptionText(e.ExceptionDetails))
		case *network.EventRequestWillBeSent:
			l.mu.Lock()
			l.urls[e.RequestID] = e.Request.Method + " " + e.Request.URL
			l.mu.Unlock()
		case *network.EventResponseReceived:
			l.response(e)
		case *network.EventLoadingFailed:
			if !strings.Contains(e.ErrorText, "BLOCKED_BY_CLIENT") {
				l.mu.Lock()
				what := l.urls[e.RequestID]
				l.mu.Unlock()
				l.addFailed(what + " -> " + e.ErrorText)
			}
		case *page.EventLifecycleEvent:
			if e.Name == "networkIdle" {
				select {
				case idle <- struct{}{}:
				default:
				}
			}
		}
	})

	// Start the browser first, on the start budget; the page work then has
	// its own shotTimeout, so a slow start does not eat it (D-508).
	if err := chromedp.Run(cctx); err != nil {
		return ShotResult{}, fmt.Errorf("screenshot failed: %w", err)
	}
	pctx, cancelP := context.WithDeadline(cctx, b.Clock.Now().Add(shotTimeout)) // real-clock: bounds a real page; the value comes from Deps.Clock
	defer cancelP()
	var png []byte
	err = chromedp.Run(pctx,
		network.Enable(), runtime.Enable(), page.SetLifecycleEventsEnabled(true),
		fetch.Enable(),
		chromedp.EmulateViewport(int64(spec.Width), 800),
		chromedp.Navigate(spec.URL),
		chromedp.ActionFunc(func(ctx context.Context) error {
			select { // let late scripts and images settle, but never past the deadline
			case <-idle:
			case <-b.Clock.After(shotIdleWait):
			case <-ctx.Done():
			}
			return nil
		}),
		chromedp.ActionFunc(func(ctx context.Context) (err error) {
			png, err = fullPage(ctx, spec.Width)
			return err
		}),
	)
	if err != nil {
		return ShotResult{}, fmt.Errorf("screenshot failed: %w", err)
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return ShotResult{Status: l.status, PNG: png, Console: l.console, Failed: l.failed}, nil
}

// gate answers one paused request: continue it or fail it, noting a refusal.
func (l *pageLog) gate(ctx context.Context, host string, e *fetch.EventRequestPaused) {
	ectx := cdp.WithExecutor(ctx, chromedp.FromContext(ctx).Target)
	if ok, why := l.allow(host, e); !ok {
		l.addFailed(fmt.Sprintf("%s %s blocked (%s)", e.Request.Method, e.Request.URL, why))
		if e.ResourceType == network.ResourceTypeDocument {
			// Failing a document request turns the frame into Chrome's error
			// page and drops the page under test (its images, its load
			// event, the screenshot). A 204 answer makes the browser stay on
			// the current page instead, with nothing submitted.
			_ = fetch.FulfillRequest(e.RequestID, http.StatusNoContent).Do(ectx)
			return
		}
		_ = fetch.FailRequest(e.RequestID, network.ErrorReasonBlockedByClient).Do(ectx)
		return
	}
	_ = fetch.ContinueRequest(e.RequestID).Do(ectx)
}

// response notes the main document's status and any 4xx or 5xx answer.
func (l *pageLog) response(e *network.EventResponseReceived) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if e.Type == network.ResourceTypeDocument && l.status == 0 {
		l.status = int(e.Response.Status)
	}
	if e.Response.Status >= 400 {
		l.failed = append(l.failed, fmt.Sprintf("%s -> %d", l.urls[e.RequestID], e.Response.Status))
	}
}

func fullPage(ctx context.Context, width int) ([]byte, error) {
	_, _, _, _, _, content, err := page.GetLayoutMetrics().Do(ctx)
	if err != nil {
		return nil, err
	}
	h := math.Min(math.Ceil(content.Height), shotHeightMax)
	clip := &page.Viewport{X: 0, Y: 0, Width: float64(width), Height: math.Max(h, 1), Scale: 1}
	return page.CaptureScreenshot().WithFormat(page.CaptureScreenshotFormatPng).WithCaptureBeyondViewport(true).WithClip(clip).Do(ctx)
}

func consoleText(e *runtime.EventConsoleAPICalled) string {
	var parts []string
	for _, a := range e.Args {
		switch {
		case a.Value != nil:
			parts = append(parts, strings.Trim(string(a.Value), `"`))
		case a.Description != "":
			parts = append(parts, a.Description)
		}
	}
	return strings.Join(parts, " ")
}

func exceptionText(d *runtime.ExceptionDetails) string {
	if d.Exception != nil && d.Exception.Description != "" {
		return d.Exception.Description
	}
	return d.Text
}
