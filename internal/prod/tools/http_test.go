package tools

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/andrewrong/foreman/internal/config/schema"
)

// PR-9: GET only, and only names from the keeper health URLs or http_allow,
// on loopback.
func TestProdHttpGetHealthOnly(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	var method atomic.Value
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		method.Store(r.Method)
		_, _ = rw.Write([]byte("status ok\n"))
	}))
	defer srv.Close()
	w.health["web"] = srv.URL + "/health"
	w.proj.Prod.HTTPAllow = []schema.HTTPAllow{{Name: "extra", URL: srv.URL + "/extra"}}

	for _, name := range []string{"web", "extra"} {
		got, err := w.do(Request{Project: "demo", Tool: "http", Target: name, As: "ann"})
		if err != nil || !strings.Contains(got, "status ok") {
			t.Fatalf("%s: %q, %v", name, got, err)
		}
	}
	if method.Load() != "GET" {
		t.Errorf("method = %v", method.Load())
	}
	if _, err := w.do(Request{Project: "demo", Tool: "http", Target: srv.URL, As: "ann"}); !isDenied(err, "unknown-http") {
		t.Errorf("raw url: %v", err)
	}
	w.health["remote"] = "http://example.com/health"
	if _, err := w.do(Request{Project: "demo", Tool: "http", Target: "remote", As: "ann"}); !isDenied(err, "non-loopback") {
		t.Errorf("non-loopback health url: %v", err)
	}
	if e := w.last(); e.Result != "denied" || e.Tool != "http" {
		t.Errorf("audit = %+v", e)
	}
}

// PR-9: a redirect to another host:port is not followed.
func TestProdHttpNoCrossHostRedirect(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	var hit atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		hit.Add(1)
		_, _ = rw.Write([]byte("other host body"))
	}))
	defer other.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/same":
			http.Redirect(rw, r, "/landed", http.StatusFound)
		case "/landed":
			_, _ = rw.Write([]byte("landed here"))
		default:
			http.Redirect(rw, r, other.URL+"/x", http.StatusFound)
		}
	}))
	defer srv.Close()
	w.health["same"] = srv.URL + "/same"
	w.health["cross"] = srv.URL + "/cross"
	if got, err := w.do(Request{Project: "demo", Tool: "http", Target: "same", As: "ann"}); err != nil || !strings.Contains(got, "landed here") {
		t.Errorf("same-host redirect: %q, %v", got, err)
	}
	got, err := w.do(Request{Project: "demo", Tool: "http", Target: "cross", As: "ann"})
	if err == nil || strings.Contains(got, "other host body") || hit.Load() != 0 {
		t.Errorf("cross-host redirect followed: %q, %v, hits %d", got, err, hit.Load())
	}
}

// D-444: an optional path (with query) is read from the service's base, the
// body comes back, and the audit row carries the path.
func TestProdHttpPathQuery(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	var seen atomic.Value
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		seen.Store(r.Method + " " + r.URL.RequestURI())
		_, _ = rw.Write([]byte("candidates: 3\n"))
	}))
	defer srv.Close()
	w.health["serve"] = srv.URL + "/health"

	got, err := w.do(Request{Project: "demo", Tool: "http", Target: "serve", Path: "/options/candidates?x=y", As: "ann"})
	if err != nil || !strings.HasPrefix(got, "HTTP 200\n") || !strings.Contains(got, "candidates: 3") {
		t.Fatalf("got %q, %v", got, err)
	}
	if seen.Load() != "GET /options/candidates?x=y" {
		t.Errorf("service saw %v", seen.Load())
	}
	if e := w.last(); e.Result != "ok" || !strings.Contains(e.ArgsDigest, "/options/candidates?x=y") {
		t.Errorf("audit = %+v", e)
	}
}

// D-444: anything that could leave the service's base is refused before any
// request is made, and the refusal is audited with the path.
func TestProdHttpPathRejected(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) { hits.Add(1) }))
	defer srv.Close()
	w.health["serve"] = srv.URL + "/health"
	for _, p := range []string{"http://evil/x", "//evil/x", "/../x", "/a/../x", "/%2e%2e/x", "macro", "/a\\b", "/a\nb", "https://evil/", "@evil/x"} {
		_, err := w.do(Request{Project: "demo", Tool: "http", Target: "serve", Path: p, As: "ann"})
		if !isDenied(err, "bad-path") {
			t.Errorf("%q: %v", p, err)
		}
	}
	if hits.Load() != 0 {
		t.Errorf("%d requests reached the service", hits.Load())
	}
	if e := w.last(); e.Result != "denied" || e.Reason != "bad-path" {
		t.Errorf("audit = %+v", e)
	}
}

// D-444: a body over the byte cap is cut and says so.
func TestProdHttpBodyTruncated(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		_, _ = rw.Write([]byte(strings.Repeat("x", httpBodyMax+5000)))
	}))
	defer srv.Close()
	w.health["serve"] = srv.URL + "/health"
	got, err := w.do(Request{Project: "demo", Tool: "http", Target: "serve", Path: "/big", As: "ann"})
	if err != nil || !strings.HasSuffix(got, "... truncated") || len(got) > httpBodyMax+100 {
		t.Fatalf("len %d, tail %q, %v", len(got), got[max(0, len(got)-30):], err)
	}
	if e := w.last(); !e.Truncated {
		t.Errorf("audit = %+v", e)
	}
}

// bigJSON is n bytes of line-structured text that ends in a marker line, so a
// cut anywhere shows.
func bigJSON(n int) string {
	line := strings.Repeat("a", 78) + "\n"
	return strings.Repeat(line, n/len(line)) + "END-MARKER\n"
}

// D-448: with file output the whole body (past the 1 MiB stdout cap and past
// prod.lines_max) comes back intact with its status and content type, and the
// audit row notes --out and the byte count, never the content.
func TestProdHttpOutWholeBody(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	body := bigJSON(3 << 20)
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		rw.Header().Set("Content-Type", "application/json")
		_, _ = rw.Write([]byte(body))
	}))
	defer srv.Close()
	w.health["serve"] = srv.URL + "/health"
	got, err := w.do(Request{Project: "demo", Tool: "http", Target: "serve", Path: "/big", ToFile: true, As: "ann"})
	if err != nil {
		t.Fatal(err)
	}
	rep, err := ParseFileReply(got)
	if err != nil || rep.Status != 200 || rep.ContentType != "application/json" || rep.Truncated || string(rep.Body) != body {
		t.Fatalf("reply: status %d, type %q, truncated %v, body %d bytes (want %d), %v", rep.Status, rep.ContentType, rep.Truncated, len(rep.Body), len(body), err)
	}
	e := w.last()
	if e.Result != "ok" || e.Truncated || !strings.Contains(e.ArgsDigest, "GET serve /big --out") || !strings.Contains(e.ArgsDigest, strconv.Itoa(len(body))) || strings.Contains(e.ArgsDigest, "END-MARKER") {
		t.Errorf("audit = %+v", e)
	}
}

// D-448: the file cap is 16 MiB; a longer body is cut there and flagged, in the
// reply and in the audit row. A secret in the body is masked as before.
func TestProdHttpOutCapped(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		_, _ = rw.Write([]byte("key " + token() + "\n"))
		_, _ = rw.Write([]byte(strings.Repeat("x", httpFileMax+5000)))
	}))
	defer srv.Close()
	w.health["serve"] = srv.URL + "/health"
	got, err := w.do(Request{Project: "demo", Tool: "http", Target: "serve", Path: "/big", ToFile: true, As: "ann"})
	if err != nil {
		t.Fatal(err)
	}
	rep, err := ParseFileReply(got)
	if err != nil || !rep.Truncated || len(rep.Body) > httpFileMax || len(rep.Body) < httpFileMax-200 || strings.Contains(string(rep.Body), token()) {
		t.Fatalf("truncated %v, body %d bytes, leaked %v, %v", rep.Truncated, len(rep.Body), strings.Contains(string(rep.Body), token()), err)
	}
	if e := w.last(); !e.Truncated {
		t.Errorf("audit = %+v", e)
	}
}
