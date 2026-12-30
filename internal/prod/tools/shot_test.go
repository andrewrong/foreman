package tools

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
)

func pngMagic() []byte { return []byte("\x89PNG\r\n\x1a\n") }

// shotSpy stands in for the browser: it records what it was asked to load.
type shotSpy struct {
	calls []ShotSpec
	hold  func(context.Context) // runs inside the call, to drive the injected clock
	res   ShotResult
	err   error
}

func (s *shotSpy) shoot(ctx context.Context, spec ShotSpec) (ShotResult, error) {
	s.calls = append(s.calls, spec)
	if s.hold != nil {
		s.hold(ctx)
	}
	return s.res, s.err
}

func shotWorld(t *testing.T, base string) (*world, *shotSpy) {
	t.Helper()
	w := newWorld(t)
	w.health["web"] = base + "/health"
	spy := &shotSpy{res: ShotResult{Status: 200, PNG: append(append([]byte{}, pngMagic()...), 1, 2, 3)}}
	w.b.Shot = spy.shoot
	return w, spy
}

// D-503: only a registered loopback http target, its base and the http path
// rules: nothing reaches the browser otherwise.
func TestProdShotTargetValidation(t *testing.T) {
	t.Parallel()
	w, spy := shotWorld(t, "http://127.0.0.1:8123")
	w.health["remote"] = "http://example.com/health"
	for _, tt := range []struct {
		name string
		r    Request
		why  string
	}{
		{"unknown name", Request{Target: "nope"}, "unknown-http"},
		{"raw url as target", Request{Target: "http://127.0.0.1:8123"}, "unknown-http"},
		{"non-loopback", Request{Target: "remote"}, "non-loopback"},
		{"no leading slash", Request{Target: "web", Path: "page"}, "bad-path"},
		{"absolute url", Request{Target: "web", Path: "http://evil.example/x"}, "bad-path"},
		{"scheme-relative", Request{Target: "web", Path: "//evil.example/x"}, "bad-path"},
		{"dot dot", Request{Target: "web", Path: "/a/../b"}, "bad-path"},
		{"width too small", Request{Target: "web", Width: 50}, "bad-width"},
		{"width too large", Request{Target: "web", Width: 100000}, "bad-width"},
	} {
		tt.r.Project, tt.r.Tool, tt.r.As = "demo", "shot", "ann"
		if _, err := w.do(tt.r); !isDenied(err, tt.why) {
			t.Errorf("%s: err = %v, want denied (%s)", tt.name, err, tt.why)
		}
	}
	if len(spy.calls) != 0 {
		t.Fatalf("the browser was asked for %+v although every request was refused", spy.calls)
	}

	got, err := w.do(Request{Project: "demo", Tool: "shot", Target: "web", Path: "/macro?x=y", As: "ann"})
	if err != nil || len(spy.calls) != 1 {
		t.Fatalf("valid shot: %v, calls %d", err, len(spy.calls))
	}
	if c := spy.calls[0]; c.URL != "http://127.0.0.1:8123/macro?x=y" || c.Width != 1280 {
		t.Errorf("browser asked for %+v, want the base url + path at width 1280", c)
	}
	if _, err := w.do(Request{Project: "demo", Tool: "shot", Target: "web", Width: 390, As: "ann"}); err != nil || spy.calls[1].Width != 390 {
		t.Errorf("--width 390: %v, %+v", err, spy.calls)
	}
	rep, err := ParseShotReply(got)
	if err != nil || !bytes.HasPrefix(rep.PNG, pngMagic()) {
		t.Errorf("reply does not carry the png: %v", err)
	}
}

// D-503 / D-335 PR-4: every shot, denied or not, is one audit row; the row
// names the target, path and width, never the image.
func TestProdShotAuditRow(t *testing.T) {
	t.Parallel()
	w, spy := shotWorld(t, "http://127.0.0.1:8123")
	spy.res.Console = []string{"console error: boom"}
	spy.res.Failed = []string{"GET /missing.png -> 404"}
	if _, err := w.do(Request{Project: "demo", Tool: "shot", Target: "web", Path: "/p", Width: 390, As: "ann"}); err != nil {
		t.Fatal(err)
	}
	e := w.last()
	if e.Tool != "shot" || e.Caller != "window:ann" || e.Target != "web" || e.Result != "ok" || e.Rows != 2 {
		t.Errorf("audit = %+v", e)
	}
	for _, want := range []string{"/p", "390"} {
		if !strings.Contains(e.ArgsDigest, want) {
			t.Errorf("digest %q lacks %q", e.ArgsDigest, want)
		}
	}
	if _, err := w.do(Request{Project: "demo", Tool: "shot", Target: "web", Path: "/a/../b", As: "ann"}); err == nil {
		t.Fatal("a .. path was served")
	}
	if e := w.last(); e.Tool != "shot" || e.Result != "denied" || e.Reason != "bad-path" {
		t.Errorf("denied audit = %+v", e)
	}
}

// D-503, D-508: the page work has a 20s limit and the browser start its own
// 60s one (the outer call limit is their sum), the png a size cap, the logged
// console and failed-request lists a count and length cap.
func TestProdShotCaps(t *testing.T) {
	t.Parallel()
	w, spy := shotWorld(t, "http://127.0.0.1:8123")
	var before, after error
	spy.hold = func(ctx context.Context) {
		w.clk.Advance(80*time.Second - time.Nanosecond)
		before = ctx.Err()
		w.clk.Advance(time.Nanosecond)
		<-ctx.Done()
		after = context.Cause(ctx)
	}
	if _, err := w.do(Request{Project: "demo", Tool: "shot", Target: "web", As: "ann"}); err != nil {
		t.Fatal(err)
	}
	spy.hold = nil
	if before != nil || !errors.Is(after, context.DeadlineExceeded) {
		t.Errorf("the browser context must live until the injected clock passes 60s start + 20s page: before=%v after=%v", before, after)
	}

	spy.res.PNG = append(append([]byte{}, pngMagic()...), make([]byte, 9<<20)...)
	if got, err := w.do(Request{Project: "demo", Tool: "shot", Target: "web", As: "ann"}); !isDenied(err, "too-large") || got != "" {
		t.Errorf("a 9 MiB png: %v", err)
	}
	if e := w.last(); e.Result != "denied" || e.Reason != "too-large" {
		t.Errorf("audit = %+v", e)
	}

	spy.res.PNG = pngMagic()
	for i := 0; i < 80; i++ {
		spy.res.Console = append(spy.res.Console, fmt.Sprintf("error %d %s", i, strings.Repeat("x", 1000)))
	}
	got, err := w.do(Request{Project: "demo", Tool: "shot", Target: "web", As: "ann"})
	if err != nil {
		t.Fatal(err)
	}
	rep, err := ParseShotReply(got)
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(rep.Text, "error "); n != 50 {
		t.Errorf("%d console lines shown, want 50", n)
	}
	if !strings.Contains(rep.Text, "30 more") || len(rep.Text) > 50*400 {
		t.Errorf("the console list is not capped (%d bytes) or lacks the 30 more marker", len(rep.Text))
	}
	if e := w.last(); !e.Truncated {
		t.Errorf("audit does not say truncated: %+v", e)
	}
}

// D-503: the browser is not installed: a clear error that says what to
// install and where, audited as an error and not as a refusal.
func TestProdShotNoBrowser(t *testing.T) {
	w, _ := shotWorld(t, "http://127.0.0.1:8123")
	w.b.Shot = nil // the real runner
	empty := t.TempDir()
	t.Setenv("PATH", empty)
	w.b.BrowserCache = empty
	w.b.BrowserPath = ""
	_, err := w.do(Request{Project: "demo", Tool: "shot", Target: "web", As: "ann"})
	if !errors.Is(err, ErrNoBrowser) {
		t.Fatalf("err = %v, want ErrNoBrowser", err)
	}
	for _, want := range []string{"chrome-headless-shell", "ms-playwright", "FOREMAN_BROWSER"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the error does not say how to fix it (%q): %v", want, err)
		}
	}
	if e := w.last(); e.Tool != "shot" || e.Result != "error" || e.Reason != "no-browser" {
		t.Errorf("audit = %+v", e)
	}
}

// D-503: console text is masked like every prod output; the image is not
// touched by masking and survives the reply intact.
func TestProdShotMasksConsoleNotImage(t *testing.T) {
	t.Parallel()
	w, spy := shotWorld(t, "http://127.0.0.1:8123")
	png := append(append([]byte{}, pngMagic()...), bytes.Repeat([]byte{0xff, 0x00, 0x0a, 'k', 'e', 'y'}, 500)...)
	spy.res.PNG = png
	tok := token()
	spy.res.Console = []string{"console error: key " + tok}
	got, err := w.do(Request{Project: "demo", Tool: "shot", Target: "web", As: "ann"})
	if err != nil {
		t.Fatal(err)
	}
	rep, err := ParseShotReply(got)
	if err != nil || !bytes.Equal(rep.PNG, png) {
		t.Fatalf("png changed in transit: %v", err)
	}
	if strings.Contains(rep.Text, tok) || !strings.Contains(rep.Text, "[REDACTED:") {
		t.Errorf("a secret in the console reached the caller: %s", rep.Text)
	}
}

// D-503: the CLI side writes the png under the caller's TMPDIR (a default
// name, or --out inside it), refuses another place and a link, and prints
// the status line, the path and what the page logged.
func TestProdShotWritesUnderTmpdir(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	rep := FormatShotReply(ShotReply{Text: "HTTP 200 web / width 1280 (4 bytes)\nconsole: boom\nfailed: GET /x -> 404", PNG: append(pngMagic(), 9)})

	def, err := ShotOutPath("", "demo", "web")
	if err != nil || filepath.Dir(def) != resolved(t, tmp) || !strings.HasSuffix(def, ".png") {
		t.Fatalf("default path %q, %v", def, err)
	}
	sum, err := WriteShot(def, rep)
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(def)
	if err != nil || !bytes.HasPrefix(data, pngMagic()) {
		t.Fatalf("file: %v", err)
	}
	if fi, _ := os.Stat(def); fi.Mode().Perm() != 0o600 {
		t.Errorf("mode %v", fi.Mode().Perm())
	}
	for _, want := range []string{"HTTP 200", "file: " + def, "console: boom", "failed: GET /x -> 404"} {
		if !strings.Contains(sum, want) {
			t.Errorf("summary lacks %q:\n%s", want, sum)
		}
	}

	own := filepath.Join(tmp, "mobile.png")
	if got, err := ShotOutPath(own, "demo", "web"); err != nil || got != resolved(t, tmp)+"/mobile.png" {
		t.Errorf("--out inside TMPDIR: %q, %v", got, err)
	}
	if _, err := ShotOutPath(filepath.Join(t.TempDir(), "x.png"), "demo", "web"); err == nil {
		t.Error("--out outside TMPDIR was accepted")
	}
	if _, err := ShotOutPath(filepath.Join(tmp, "..", "x.png"), "demo", "web"); err == nil {
		t.Error("--out climbing out of TMPDIR was accepted")
	}
	link := filepath.Join(tmp, "link.png")
	if err := os.Symlink(def, link); err != nil {
		t.Fatal(err)
	}
	if _, err := ShotOutPath(link, "demo", "web"); err == nil {
		t.Error("--out through a symlink was accepted")
	}
}

func resolved(t *testing.T, p string) string {
	t.Helper()
	r, err := filepath.EvalSymlinks(p)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// D-503: with a real headless browser, a local page is captured; the page's
// console errors and failed requests come back, a request to another host is
// not made, and a form submit is not sent. Skipped when no browser is installed.
func TestProdShotRealBrowser(t *testing.T) {
	var other atomic.Int32
	foreign := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) { other.Add(1) }))
	defer foreign.Close()
	var posts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method != http.MethodGet:
			posts.Add(1)
		case r.URL.Path == "/page":
			rw.Header().Set("Content-Type", "text/html")
			_, _ = fmt.Fprintf(rw, `<html><body style="background:#336"><h1>hello shot</h1>
<img src="/missing.png"><img src=%q>
<form id=f method=post action="/submit"><input name=a value=b></form>
<script>console.error("page boom"); document.getElementById("f").submit();</script></body></html>`, foreign.URL+"/x.png")
		default:
			http.NotFound(rw, r)
		}
	}))
	defer srv.Close()

	w := newWorld(t)
	w.health["web"] = srv.URL + "/health"
	w.b.Shot = nil
	w.b.Clock = clock.Real() // a real browser needs a real deadline
	if home, err := os.UserCacheDir(); err == nil {
		w.b.BrowserCache = home
	}
	w.b.BrowserPath = os.Getenv("FOREMAN_BROWSER")
	bin, err := FindBrowser(w.b.BrowserPath, w.b.BrowserCache)
	if err != nil {
		t.Skip("no headless browser installed: " + err.Error())
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second) // hang-guard
	defer cancel()
	began := clock.Real().Now()
	got, err := w.b.Do(ctx, Request{Project: "demo", Tool: "shot", Target: "web", Path: "/page", Width: 390, As: "ann"})
	if err != nil {
		diagnoseBrowser(t, bin, clock.Real().Now().Sub(began))
		t.Fatal(err)
	}
	rep, err := ParseShotReply(got)
	if err != nil || !bytes.HasPrefix(rep.PNG, pngMagic()) || len(rep.PNG) < 500 {
		t.Fatalf("no png in the reply (%d bytes): %v", len(rep.PNG), err)
	}
	for _, want := range []string{"HTTP 200", "page boom", "/missing.png"} {
		if !strings.Contains(rep.Text, want) {
			t.Errorf("reply lacks %q:\n%s", want, rep.Text)
		}
	}
	if other.Load() != 0 || posts.Load() != 0 {
		t.Errorf("the page reached another host %d times and posted %d times", other.Load(), posts.Load())
	}
}

// D-503: a host whose kernel refuses the browser's own sandbox (Ubuntu 23.10+
// with unprivileged user namespaces off, found on the CI runner) gets one
// retry with --no-sandbox; any other start failure is not retried.
func TestProdShotRetriesWithoutSandboxWhenKernelRefuses(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, stderr string
		wantRuns     int
	}{
		{"sandbox refused", "FATAL:zygote_host_impl_linux.cc:144] No usable sandbox! see docs", 2},
		{"other failure", "FATAL: missing libfoo.so", 1},
		{"start dies with no reason given (D-508)", "", 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fake, runs := fakeBrowser(t, tc.stderr)
			w, _ := shotWorld(t, "http://127.0.0.1:8123")
			w.b.Shot = nil
			w.b.BrowserPath = fake
			w.b.UserNSRefused = func() bool { return false }
			_, err := w.do(Request{Project: "demo", Tool: "shot", Target: "web", As: "ann"})
			if err == nil {
				t.Fatal("a failing browser must fail the call")
			}
			data, _ := os.ReadFile(runs)
			lines := strings.Split(strings.TrimSpace(string(data)), "\n")
			if len(lines) != tc.wantRuns {
				t.Fatalf("browser started %d times, want %d:\n%s", len(lines), tc.wantRuns, data)
			}
			if strings.Contains(lines[0], "--no-sandbox") {
				t.Errorf("the first start must keep the sandbox: %s", lines[0])
			}
			if tc.wantRuns == 2 && !strings.Contains(lines[1], "--no-sandbox") {
				t.Errorf("the retry lacks --no-sandbox: %s", lines[1])
			}
		})
	}
}

// D-503: starting the browser with a sandbox the kernel refuses costs seconds
// on a loaded CI host (its crash report), which the 20 s budget cannot spare.
// A host known to refuse it (user namespaces off or restricted) starts the
// browser without the sandbox at once, and a refusal found by the retry is
// remembered so only the first call pays.
func TestProdShotStartsWithoutSandboxWhenHostRefusesIt(t *testing.T) {
	t.Parallel()
	call := func(w *world) {
		_, _ = w.do(Request{Project: "demo", Tool: "shot", Target: "web", As: "ann"})
	}
	t.Run("known refusal skips the sandbox first", func(t *testing.T) {
		fake, runs := fakeBrowser(t, "FATAL: whatever")
		w, _ := shotWorld(t, "http://127.0.0.1:8123")
		w.b.Shot, w.b.BrowserPath = nil, fake
		w.b.UserNSRefused = func() bool { return true }
		call(w)
		data, _ := os.ReadFile(runs)
		if n := strings.Count(string(data), "\n"); n != 1 || !strings.Contains(string(data), "--no-sandbox") {
			t.Errorf("want one start with --no-sandbox, got %d:\n%s", n, data)
		}
	})
	t.Run("a refusal found by the retry is remembered", func(t *testing.T) {
		fake, runs := fakeBrowser(t, "FATAL: No usable sandbox! x")
		w, _ := shotWorld(t, "http://127.0.0.1:8123")
		w.b.Shot, w.b.BrowserPath = nil, fake
		w.b.UserNSRefused = func() bool { return false }
		call(w)
		call(w)
		data, _ := os.ReadFile(runs)
		if n := strings.Count(string(data), "\n"); n != 3 {
			t.Errorf("want 3 starts (sandbox, retry, then straight to --no-sandbox), got %d:\n%s", n, data)
		}
	})
}

// fakeBrowser writes a shell script that appends its argv to a runs file,
// prints stderr and dies; it returns the script and the runs file. The script
// closes its output and then stays alive until chromedp kills it: chromedp
// closes the stdout pipe as soon as the process has exited (cmd.Wait), which can
// drop output the reader has not read yet, so a script that exits at once loses
// its stderr on a loaded host. EOF on the open pipe is what ends the read.
func fakeBrowser(t *testing.T, stderr string) (fake, runs string) {
	t.Helper()
	dir := t.TempDir()
	runs = filepath.Join(dir, "runs")
	fake = filepath.Join(dir, "fake-browser")
	script := "#!/bin/sh\necho \"$@\" >> '" + runs + "'\necho '" + stderr + "' >&2\nexec >&- 2>&-\nexec sleep 60\n"
	if err := os.WriteFile(fake, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return fake, runs
}

// D-503: the sysctls that make Chrome's sandbox unusable on Linux.
func TestUserNsRefusedReadsSysctls(t *testing.T) {
	t.Parallel()
	read := func(m map[string]string) func(string) string {
		return func(p string) string { return m[p] }
	}
	for _, tc := range []struct {
		name string
		m    map[string]string
		want bool
	}{
		{"apparmor restricts", map[string]string{"/proc/sys/kernel/apparmor_restrict_unprivileged_userns": "1\n"}, true},
		{"no user namespaces", map[string]string{"/proc/sys/user/max_user_namespaces": "0\n"}, true},
		{"debian switch off", map[string]string{"/proc/sys/kernel/unprivileged_userns_clone": "0\n"}, true},
		{"open host", map[string]string{"/proc/sys/kernel/apparmor_restrict_unprivileged_userns": "0\n", "/proc/sys/user/max_user_namespaces": "63000\n"}, false},
		{"unreadable", map[string]string{}, false},
	} {
		if got := userNSRefused(read(tc.m)); got != tc.want {
			t.Errorf("%s: %v, want %v", tc.name, got, tc.want)
		}
	}
}
