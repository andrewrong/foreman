package web

import (
	"encoding/json"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/keeper/peek"
)

const (
	host = "mac.example.ts.net"
)

func t0() time.Time { return time.Date(2026, 12, 17, 3, 4, 5, 0, time.UTC) }

// env is a web handler over a temp home with a fake foremand on the socket.
type env struct {
	home    string
	socket  string
	h       http.Handler
	targets []peek.Target
	prs     string   // what the fake daemon answers on /v1/prs
	seen    []string // daemon requests of the pipeline paths (RequestURI)
	synced  []string // bodies the daemon got on /v1/ops/sync-now (D-506)
	syncAns int      // the status the fake daemon answers there; 0 is 200
	opsGot  []string // "<op> <body>" of the answer/cancel/resume calls the daemon got (D-507)
	opRefus bool     // the fake daemon refuses them with 409
	audit   string   // what it answers on /v1/web-audit
	tools   string   // what it answers on /v1/tools/versions (D-560)
}

// newEnv wires the real handler; with daemon the socket answers /v1/status
// with statusBody.
func newEnv(t *testing.T, daemon bool, statusBody string) *env {
	t.Helper()
	// A short path: unix socket paths are limited to about 100 bytes.
	home, err := os.MkdirTemp("", "fw")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(home) })
	e := &env{home: home, socket: filepath.Join(home, "s.sock")}
	if daemon {
		ln, err := net.Listen("unix", e.socket)
		if err != nil {
			t.Fatal(err)
		}
		mux := http.NewServeMux()
		mux.HandleFunc("/v1/prs", func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(e.prs))
		})
		mux.HandleFunc("/v1/tools/versions", func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(e.tools))
		})
		mux.HandleFunc("/v1/status", func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(statusBody))
		})
		mux.HandleFunc("POST /v1/ops/sync-now", func(w http.ResponseWriter, r *http.Request) {
			b, _ := io.ReadAll(r.Body)
			e.synced = append(e.synced, string(b))
			w.Header().Set("Content-Type", "application/json")
			if e.syncAns != 0 {
				w.WriteHeader(e.syncAns)
				_, _ = w.Write([]byte(`{"allowed":false,"reason":"too soon","retry_after_seconds":42}`))
				return
			}
			_, _ = w.Write([]byte(`{"allowed":true,"message":"started"}`))
		})
		for _, op := range []string{"answer", "cancel", "resume"} { // D-507
			mux.HandleFunc("POST /v1/ops/"+op, func(w http.ResponseWriter, r *http.Request) {
				b, _ := io.ReadAll(r.Body)
				e.opsGot = append(e.opsGot, op+" "+string(b))
				w.Header().Set("Content-Type", "application/json")
				if e.opRefus {
					w.WriteHeader(http.StatusConflict)
					_, _ = w.Write([]byte(`{"ok":false,"reason":"现在不能 continue"}`))
					return
				}
				_, _ = w.Write([]byte(`{"ok":true,"message":"done"}`))
			})
		}
		mux.HandleFunc("GET /v1/web-audit", func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(e.audit))
		})
		for _, name := range []string{"recent", "requirement"} { // D-497: answered with the daemon's golden bodies
			path, file := "/v1/requirements/recent", "recent.golden.json"
			if name == "requirement" {
				path, file = "/v1/requirement", "requirement.golden.json"
			}
			mux.HandleFunc(path, func(w http.ResponseWriter, r *http.Request) {
				body, err := os.ReadFile(filepath.Join("..", "..", "web", "fixtures", file))
				if err != nil {
					http.Error(w, err.Error(), 500)
					return
				}
				e.seen = append(e.seen, r.URL.RequestURI())
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write(body)
			})
		}
		srv := &http.Server{Handler: mux}
		go func() { _ = srv.Serve(ln) }()
		t.Cleanup(func() { _ = srv.Close() })
	}
	e.h = New(Options{
		Home: home, Socket: e.socket,
		Build: "test-build", Clock: clock.NewFake(t0()),
		Targets: func() []peek.Target { return e.targets },
		Probe:   func(int, string) string { return peek.Live },
		// Whether web/dist was built on this machine must not change the tests.
		Assets: func() (fs.FS, bool) { return nil, false },
	})
	return e
}

type reqOpt func(*http.Request)

func with(k, v string) reqOpt { return func(r *http.Request) { r.Header.Set(k, v) } }

// do sends a request that passes every guard unless an option changes it.
func (e *env) do(method, path string, opts ...reqOpt) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, "http://"+host+path, nil)
	r.RemoteAddr = "127.0.0.1:50000"
	for _, o := range opts {
		o(r)
	}
	w := httptest.NewRecorder()
	e.h.ServeHTTP(w, r)
	return w
}

// golden compares body, re-indented, with web/fixtures/<name>: the contract the
// frontend's types are written against. FOREMAN_UPDATE_GOLDEN=1 rewrites it.
func golden(t *testing.T, name string, body []byte) {
	t.Helper()
	var raw any
	if err := json.Unmarshal(body, &raw); err != nil {
		t.Fatal(err)
	}
	pretty, _ := json.MarshalIndent(raw, "", "  ")
	path := filepath.Join("..", "..", "web", "fixtures", name)
	if os.Getenv("FOREMAN_UPDATE_GOLDEN") == "1" {
		writeFile(t, path, string(pretty)+"\n")
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(pretty)+"\n" != string(want) {
		t.Fatalf("differs from %s:\n%s", path, pretty)
	}
}

func decode(t *testing.T, w *httptest.ResponseRecorder) Envelope {
	t.Helper()
	var env Envelope
	if err := json.Unmarshal(w.Body.Bytes(), &env); err != nil {
		t.Fatalf("body is not an envelope: %v\n%s", err, w.Body.String())
	}
	return env
}

// D-490: only a loopback source is served (tailnet forwarding is external and
// no identity or Host is configured); any Host name and any identity header are
// accepted as they carry no authority; /healthz is not source-checked.
func TestWebServesLoopbackSourcesOnly(t *testing.T) {
	e := newEnv(t, true, `{}`)
	cases := []struct {
		name string
		opts []reqOpt
		want int
	}{
		{"all guards pass", nil, 200},
		{"any host name", []reqOpt{func(r *http.Request) { r.Host = "other.example.net" }}, 200},
		{"source is not loopback", []reqOpt{func(r *http.Request) { r.RemoteAddr = "100.64." + "0.9:4000" }}, 403},
		{"source is an unparsable address", []reqOpt{func(r *http.Request) { r.RemoteAddr = "garbage" }}, 403},
	}
	for _, c := range cases {
		if got := e.do("GET", "/api/services", c.opts...).Code; got != c.want {
			t.Errorf("%s: status %d, want %d", c.name, got, c.want)
		}
	}
	bare := func(r *http.Request) {
		r.RemoteAddr = "100.64." + "0.9:4000"
		r.Host = "x"
	}
	if w := e.do("GET", "/healthz", bare); w.Code != 200 || strings.TrimSpace(w.Body.String()) != "ok" {
		t.Errorf("/healthz unguarded: %d %q", w.Code, w.Body.String())
	}
}

// D-490: a POST needs an Origin whose host equals the request Host header, a
// same-origin Sec-Fetch-Site when the browser sends one, a JSON body type and
// the custom header. There is
// no POST route yet: a request that passes still gets 404, never 2xx.
func TestWebPostGuards(t *testing.T) {
	e := newEnv(t, true, `{}`)
	good := []reqOpt{
		with("Origin", "https://"+host), with("Sec-Fetch-Site", "same-origin"),
		with("Content-Type", "application/json; charset=utf-8"), with("X-Foreman-Web", "1"),
	}
	if got := e.do("POST", "/api/anything", good...).Code; got != http.StatusNotFound {
		t.Fatalf("a fully guarded POST reaches routing: status %d, want 404", got)
	}
	drop := func(k string) []reqOpt {
		return append(append([]reqOpt{}, good...), func(r *http.Request) { r.Header.Del(k) })
	}
	// Any scheme is fine behind a forwarder; the host must match the request.
	if got := e.do("POST", "/api/anything", append(append([]reqOpt{}, good...), with("Origin", "http://"+host))...).Code; got != http.StatusNotFound {
		t.Fatalf("http origin with the matching host: status %d, want 404", got)
	}
	if got := e.do("POST", "/api/anything", drop("Sec-Fetch-Site")...).Code; got != http.StatusNotFound {
		t.Fatalf("no Sec-Fetch-Site (an old browser or curl): status %d, want 404", got)
	}
	bad := map[string][]reqOpt{
		"no origin":          drop("Origin"),
		"foreign origin":     append(append([]reqOpt{}, good...), with("Origin", "https://evil.example.com")),
		"origin with a port": append(append([]reqOpt{}, good...), with("Origin", "https://"+host+":8443")),
		"unparsable origin":  append(append([]reqOpt{}, good...), with("Origin", "null")),
		"cross-site":         append(append([]reqOpt{}, good...), with("Sec-Fetch-Site", "cross-site")),
		"same-site only":     append(append([]reqOpt{}, good...), with("Sec-Fetch-Site", "same-site")),
		"form content type":  append(append([]reqOpt{}, good...), with("Content-Type", "application/x-www-form-urlencoded")),
		"no content type":    drop("Content-Type"),
		"no custom header":   drop("X-Foreman-Web"),
	}
	for name, opts := range bad {
		if got := e.do("POST", "/api/anything", opts...).Code; got != http.StatusForbidden {
			t.Errorf("%s: status %d, want 403", name, got)
		}
	}
	for _, m := range []string{"PUT", "DELETE", "PATCH"} {
		if got := e.do(m, "/api/services", good...).Code; got != http.StatusMethodNotAllowed {
			t.Errorf("%s: status %d, want 405", m, got)
		}
	}
}

// D-490: no CORS, a strict CSP, no sniffing; an API answer is never cached.
func TestWebSecurityHeaders(t *testing.T) {
	e := newEnv(t, true, `{}`)
	w := e.do("GET", "/api/services", with("Origin", "https://evil.example.com"))
	h := w.Header()
	if csp := h.Get("Content-Security-Policy"); !strings.Contains(csp, "default-src 'self'") || !strings.Contains(csp, "frame-ancestors 'none'") || strings.Contains(csp, "unsafe") {
		t.Errorf("CSP = %q", csp)
	}
	if h.Get("X-Content-Type-Options") != "nosniff" || h.Get("Cache-Control") != "no-store" {
		t.Errorf("headers = %v", h)
	}
	for k := range h {
		if strings.HasPrefix(strings.ToLower(k), "access-control-") {
			t.Errorf("CORS header %s", k)
		}
	}
	if got := e.do("OPTIONS", "/api/services", with("Origin", "https://evil.example.com"), with("Access-Control-Request-Method", "GET")).Code; got != http.StatusMethodNotAllowed {
		t.Errorf("preflight status %d, want 405", got)
	}
}

// D-490: only allowlisted (method, path) pairs reach the daemon; the answer is
// wrapped in the envelope with the daemon's JSON untouched in data.
func TestWebProxyAllowlist(t *testing.T) {
	e := newEnv(t, true, `{"requirements":[{"id":"R-1"}],"queue":[]}`)
	w := e.do("GET", "/api/v1/status")
	if w.Code != 200 {
		t.Fatalf("status %d: %s", w.Code, w.Body.String())
	}
	golden(t, "status.up.golden.json", w.Body.Bytes())
	env := decode(t, w)
	if !env.Daemon.Up || env.Build != "test-build" || env.GeneratedAt != "2026-12-17T03:04:05Z" {
		t.Fatalf("envelope = %+v", env)
	}
	if string(env.Data) != `{"requirements":[{"id":"R-1"}],"queue":[]}` {
		t.Fatalf("data = %s", env.Data)
	}
	for _, p := range []string{"/api/v1/resume", "/api/v1/cancel", "/api/v1/nope", "/api/v1/status/extra", "/api/"} {
		if got := e.do("GET", p).Code; got != http.StatusNotFound {
			t.Errorf("GET %s: status %d, want 404", p, got)
		}
	}
	if got := e.do("POST", "/api/v1/status", with("Origin", "https://"+host), with("Sec-Fetch-Site", "same-origin"), with("Content-Type", "application/json"), with("X-Foreman-Web", "1")).Code; got != http.StatusNotFound {
		t.Errorf("POST /api/v1/status: status %d, want 404 (the allowlist is GET only)", got)
	}
}

// D-490: with the daemon down the proxy answers 200 with daemon.up=false and
// data null, so the page still renders; a daemon that answers an error or
// non-JSON is a 502 with the reason.
func TestWebProxyDaemonDown(t *testing.T) {
	e := newEnv(t, false, "")
	w := e.do("GET", "/api/v1/status")
	if w.Code != 200 {
		t.Fatalf("status %d, want 200", w.Code)
	}
	golden(t, "status.down.golden.json", w.Body.Bytes())
	env := decode(t, w)
	if env.Daemon.Up || string(env.Data) != "null" || env.Build != "test-build" || env.GeneratedAt == "" {
		t.Fatalf("envelope = %+v data %s", env, env.Data)
	}
	bad := newEnv(t, true, `not json`)
	if w := bad.do("GET", "/api/v1/status"); w.Code != http.StatusBadGateway || decode(t, w).Error == "" {
		t.Fatalf("non-JSON upstream: %d %s", w.Code, w.Body.String())
	}
}

// D-490: until the frontend is built the binary serves the "not built" page and
// the API keeps working; a built dist replaces it (covered in assets_test).
func TestWebServesPlaceholderWhenUnbuilt(t *testing.T) {
	e := newEnv(t, true, `{}`)
	for _, p := range []string{"/", "/requirements/R-1"} {
		w := e.do("GET", p)
		if w.Code != 200 || !strings.Contains(w.Body.String(), "not built") || !strings.HasPrefix(w.Header().Get("Content-Type"), "text/html") {
			t.Errorf("GET %s: %d %q", p, w.Code, w.Body.String())
		}
	}
}

func writeFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func holdLock(t *testing.T, home string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(home, "run"), 0o700); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(filepath.Join(home, "run", "keeper.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.Close() })
}

// servicesFixture lays out three services: a healthy one, one with an open
// problem and failing health, and one the keeper never wrote anything for.
func servicesFixture(t *testing.T, e *env) {
	t.Helper()
	const pid = `{"pid":4242,"start_time":"2026-12-01T00:00:00Z"}`
	svc := func(n string) string { return filepath.Join(e.home, "services", n) }
	writeFile(t, svc("alpha")+"/run/pid.json", pid)
	writeFile(t, svc("alpha")+"/run/checks.json", `{"log":{},"disk":{}}`)
	writeFile(t, svc("alpha")+"/deploy.jsonl", `{"time":"2026-12-16T08:00:00Z","service":"alpha","from":"aaa","to":"bbb","result":"ok","seconds":12.5}`+"\n")
	writeFile(t, svc("beta")+"/run/pid.json", pid)
	writeFile(t, svc("beta")+"/run/checks.json", `{"health_bad":4,"problems":{"error_spike":{"since":"2026-12-16T10:00:00Z","detail":"errors in the log"}},"log":{},"disk":{}}`)
	writeFile(t, svc("beta")+"/run/state.json", `{"reason":"health","since":"2026-12-16T10:05:00Z"}`)
	writeFile(t, svc("gamma")+"/placeholder", "")
	// A docker-way service has no pid.json: its health is the container watch.
	writeFile(t, svc("delta")+"/run/docker-watch.json", `{"state":"stopped","since":"2026-12-16T09:30:00Z","detail":"container delta-1 exited","bad":2}`)
	writeFile(t, svc("delta")+"/run/health-history.jsonl", `{"at":"2026-12-16T09:30:00Z","source":"docker","state":"bad","detail":"container delta-1 exited"}
{"at":"2026-12-10T07:00:00Z","source":"docker","state":"bad","detail":"container delta-1 unhealthy"}
{"at":"2026-12-10T07:10:00Z","source":"docker","state":"ok"}
{"at":"2026-11-01T07:00:00Z","source":"docker","state":"bad","detail":"outside the window"}
`)
	// D-501: the per-check log; one check is older than 24 hours, one line is damaged.
	writeFile(t, svc("alpha")+"/run/health-checks.jsonl", `{"at":"2026-12-16T02:00:00Z","ok":true,"code":200}
{"at":"2026-12-16T20:00:00Z","ok":true,"code":200}
not json
{"at":"2026-12-17T02:58:05Z","ok":false,"code":503}
{"at":"2026-12-17T02:59:05Z","ok":false,"err":"dial tcp 127.0.0.1:9: connect: connection refused"}
{"at":"2026-12-17T03:00:05Z","ok":true,"code":200}
`)
	writeFile(t, svc("delta")+"/run/health-checks.jsonl", `{"at":"2026-12-17T03:03:05Z","ok":false,"err":"container delta-1 exited"}
`)
	e.targets = []peek.Target{{Name: "alpha", Dir: svc("alpha"), Way: "host", Project: "acme/alpha"}, {Name: "beta", Dir: svc("beta"), Way: "host"},
		{Name: "delta", Dir: svc("delta"), Way: "docker", Project: "acme/delta"}}
}

// D-490 O2/R4: /api/services is built from the keeper's files and works with
// foremand down; the envelope matches the golden fixture the frontend builds on.
func TestWebServicesFromKeeperFiles(t *testing.T) {
	e := newEnv(t, false, "")
	servicesFixture(t, e)
	holdLock(t, e.home)
	w := e.do("GET", "/api/services")
	if w.Code != 200 {
		t.Fatalf("status %d: %s", w.Code, w.Body.String())
	}
	golden(t, "services.golden.json", w.Body.Bytes())
	env := decode(t, w)
	if env.Daemon.Up {
		t.Fatal("daemon.up with no daemon")
	}
}

// D-490 R4: missing or stale evidence is "unknown", never healthy: no keeper,
// no checks file, nothing but an empty directory.
func TestWebServicesUnknownNotHealthy(t *testing.T) {
	e := newEnv(t, false, "")
	servicesFixture(t, e) // no keeper lock held: its files are not evidence
	var data peek.Snapshot
	env := decode(t, e.do("GET", "/api/services"))
	if err := json.Unmarshal(env.Data, &data); err != nil {
		t.Fatal(err)
	}
	if data.Keeper != peek.KeeperNotRunning || len(data.Services) != 4 {
		t.Fatalf("data = %+v", data)
	}
	for _, s := range data.Services {
		if s.Status == peek.OK {
			t.Errorf("%s is ok without a running keeper", s.Name)
		}
		if s.Status != peek.Unknown {
			t.Errorf("%s status %q, want unknown (live process but unsupervised data)", s.Name, s.Status)
		}
	}
	if strings.Contains(string(env.Data), `"problems":null`) {
		t.Errorf("a null slice in the payload (must be []): %s", env.Data)
	}
}

// D-494: the PR mirror is readable through the proxy as /api/prs, the daemon's
// JSON untouched in data; the daemon's own path is not reachable from outside.
func TestWebProxyServesPrs(t *testing.T) {
	e := newEnv(t, true, `{}`)
	e.prs = `{"projects":[{"project":"widgets","repo":"acme/widgets","last_synced_at":"2026-12-02T08:50:00Z","sync_error":"","backoff_until":"","prs":[]}]}`
	w := e.do("GET", "/api/prs")
	if w.Code != 200 {
		t.Fatalf("status %d: %s", w.Code, w.Body.String())
	}
	if env := decode(t, w); !env.Daemon.Up || string(env.Data) != e.prs {
		t.Fatalf("envelope = %+v data %s", env, env.Data)
	}
	if got := e.do("GET", "/api/v1/prs").Code; got != http.StatusNotFound {
		t.Errorf("GET /api/v1/prs: status %d, want 404", got)
	}
	if got := e.do("POST", "/api/prs", with("Origin", "https://"+host), with("Sec-Fetch-Site", "same-origin"), with("Content-Type", "application/json"), with("X-Foreman-Web", "1")).Code; got != http.StatusNotFound {
		t.Errorf("POST /api/prs: status %d, want 404", got)
	}
}

// test:web-proxy-serves-tool-versions (D-560): the tool version table is one
// more exact GET passthrough; the daemon's JSON arrives untouched in data, and
// nothing but GET reaches it.
func TestWebProxyServesToolVersions(t *testing.T) {
	e := newEnv(t, true, `{}`)
	e.tools = `{"source":"mise.toml","tools":[{"tool":"go","locked":"1.27.1"}],"projects":[]}`
	w := e.do("GET", "/api/v1/tools/versions")
	if w.Code != 200 {
		t.Fatalf("status %d: %s", w.Code, w.Body.String())
	}
	if env := decode(t, w); !env.Daemon.Up || string(env.Data) != e.tools {
		t.Fatalf("envelope = %+v data %s", env, env.Data)
	}
	if got := e.do("GET", "/api/v1/tools/versions/x").Code; got != http.StatusNotFound {
		t.Errorf("GET .../x: status %d, want 404", got)
	}
	if got := e.do("POST", "/api/v1/tools/versions", with("Origin", "https://"+host), with("Sec-Fetch-Site", "same-origin"), with("Content-Type", "application/json"), with("X-Foreman-Web", "1")).Code; got != http.StatusNotFound {
		t.Errorf("POST: status %d, want 404", got)
	}
}

// test:web-services-docker-way-health (D-493): a docker-way service shows what
// the keeper's container watch recorded, with the way, project and since;
// without the keeper running the same record is unknown.
func TestWebServicesDockerWayHealth(t *testing.T) {
	e := newEnv(t, false, "")
	servicesFixture(t, e)
	holdLock(t, e.home)
	var data peek.Snapshot
	if err := json.Unmarshal(decode(t, e.do("GET", "/api/services")).Data, &data); err != nil {
		t.Fatal(err)
	}
	var delta peek.Service
	for _, s := range data.Services {
		if s.Name == "delta" {
			delta = s
		}
	}
	if delta.Status != peek.Down || delta.Way != "docker" || delta.Project != "acme/delta" || delta.Since != "2026-12-16T09:30:00Z" || delta.Detail != "container delta-1 exited" {
		t.Fatalf("delta = %+v", delta)
	}
}

// test:web-services-history (D-493): GET /api/services/history answers the
// failure episodes of every service inside the 7 day window, newest first,
// from the keeper's health history files; an episode with no recovery yet has
// an empty "ended"; with them go the checks of the last 24 hours, oldest first
// (D-501). It matches the golden fixture.
func TestWebServicesHistory(t *testing.T) {
	e := newEnv(t, false, "")
	servicesFixture(t, e)
	w := e.do("GET", "/api/services/history")
	if w.Code != 200 {
		t.Fatalf("status %d: %s", w.Code, w.Body.String())
	}
	golden(t, "services.history.golden.json", w.Body.Bytes())
}

// test:web-proxy-pipeline-endpoints (D-497): the recent list and one requirement
// pass through the allowlist with the daemon's own bodies; the id is validated
// before it reaches the daemon and is the only query forwarded.
func TestWebProxyPipelineEndpoints(t *testing.T) {
	e := newEnv(t, true, `{}`)
	w := e.do("GET", "/api/v1/requirements/recent?x=1")
	if w.Code != 200 || !decode(t, w).Daemon.Up {
		t.Fatalf("recent = %d %s", w.Code, w.Body)
	}
	golden(t, "recent.golden.json", []byte(string(decode(t, w).Data)))
	w = e.do("GET", "/api/v1/requirement?id=R-beta-1&evil=1")
	if w.Code != 200 {
		t.Fatalf("requirement = %d %s", w.Code, w.Body)
	}
	golden(t, "requirement.golden.json", []byte(string(decode(t, w).Data)))
	want := []string{"/v1/requirements/recent", "/v1/requirement?id=R-beta-1"}
	if strings.Join(e.seen, " ") != strings.Join(want, " ") {
		t.Errorf("daemon saw %v, want %v (no stray query)", e.seen, want)
	}
	for _, bad := range []string{"", "?id=", "?id=../v1/status", "?id=R-1%26x%3D1", "?id=" + strings.Repeat("a", 65)} {
		e.seen = nil
		if w := e.do("GET", "/api/v1/requirement"+bad); w.Code != 400 || len(e.seen) != 0 {
			t.Errorf("id %q: %d, daemon saw %v; want 400 and nothing forwarded", bad, w.Code, e.seen)
		}
	}
	if w := e.do("POST", "/api/v1/requirement?id=R-1"); w.Code == 200 {
		t.Errorf("POST passed the allowlist")
	}
	down := newEnv(t, false, "")
	if w := down.do("GET", "/api/v1/requirement?id=R-1"); w.Code != 200 || decode(t, w).Daemon.Up {
		t.Errorf("daemon down: %d %s", w.Code, w.Body)
	}
}
