package server

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
)

// stubLife is a LifecycleHooks over plain fields.
type stubLife struct {
	health   HealthInfo
	drain    DrainInfo
	ttl      time.Duration
	resumed  int
	drainReq int
}

func (s *stubLife) hooks() *LifecycleHooks {
	return &LifecycleHooks{
		Health: func() HealthInfo { return s.health },
		Drain:  func(ttl time.Duration) { s.ttl, s.drain.Draining, s.drain.Ready = ttl, true, true; s.drainReq++ },
		State:  func() DrainInfo { return s.drain },
		Resume: func() { s.drain, s.resumed = DrainInfo{}, s.resumed+1 },
	}
}

func call(t *testing.T, h http.Handler, method, path, body string) (int, string) {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	raw, _ := io.ReadAll(rec.Body)
	return rec.Code, string(raw)
}

// test:lifecycle-listener-loopback-only (D-140): the handler of the loopback
// listener answers /health and /lifecycle/* and nothing of the status, prod or
// command API; the listener refuses a non-loopback address.
func TestLifecycleListenerLoopbackOnly(t *testing.T) {
	life := &stubLife{health: HealthInfo{OK: true}}
	src := Source{Work: newWork(t), Clock: clock.NewFake(time.Unix(1_700_000_000, 0)), Home: t.TempDir(), Lifecycle: life.hooks(),
		Resume: func(context.Context, string, string) (string, error) {
			t.Error("a command was reachable on the service handler")
			return "", nil
		}}
	h := src.ServiceHandler()

	if code, _ := call(t, h, "GET", HealthPath, ""); code != http.StatusOK {
		t.Fatalf("health: %d", code)
	}
	life.health = HealthInfo{Reason: "the scheduler loop has not ticked for 4m0s"}
	code, body := call(t, h, "GET", HealthPath, "")
	var hi HealthInfo
	if code != http.StatusServiceUnavailable || json.Unmarshal([]byte(body), &hi) != nil || hi.OK || !strings.Contains(hi.Reason, "ticked") {
		t.Fatalf("unhealthy: %d %s", code, body)
	}

	if code, _ := call(t, h, "POST", LifecycleDrainPath, `{"ttl_seconds":600}`); code != http.StatusOK || life.ttl != 10*time.Minute {
		t.Fatalf("drain: %d ttl %s", code, life.ttl)
	}
	if code, _ := call(t, h, "POST", LifecycleDrainPath, ``); code != http.StatusOK || life.ttl != DefaultDrainTTL {
		t.Fatalf("drain without a ttl: %d ttl %s", code, life.ttl)
	}
	if _, _ = call(t, h, "POST", LifecycleDrainPath, `{"ttl_seconds":9999999}`); life.ttl != MaxDrainTTL {
		t.Fatalf("an unbounded ttl was accepted: %s", life.ttl)
	}
	code, body = call(t, h, "GET", LifecycleDrainPath, "")
	var d DrainInfo
	if code != http.StatusOK || json.Unmarshal([]byte(body), &d) != nil || !d.Draining || !d.Ready {
		t.Fatalf("poll: %d %s", code, body)
	}
	if code, _ := call(t, h, "POST", LifecycleResume, ""); code != http.StatusOK || life.resumed != 1 {
		t.Fatalf("resume: %d", code)
	}

	for _, p := range []struct{ method, path string }{{"GET", StatusPath}, {"POST", ResumePath}, {"POST", CancelPath}, {"POST", ReqAddPath}, {"POST", OnboardPath}, {"POST", ProdPath}} {
		if code, _ := call(t, h, p.method, p.path, `{}`); code != http.StatusNotFound && code != http.StatusMethodNotAllowed {
			t.Errorf("%s %s is served on the loopback listener: %d", p.method, p.path, code)
		}
	}
	if code, _ := call(t, Source{}.ServiceHandler(), "GET", HealthPath, ""); code != http.StatusNotImplemented {
		t.Errorf("a daemon without hooks answered health: %d", code)
	}

	for _, addr := range []string{"example.com" + ":27740", "127.0.0.1", "[::]:27740", "[::1]:27740"} {
		if ln, err := ListenService(addr); err == nil {
			_ = ln.Close()
			t.Errorf("ListenService(%q) bound a non-loopback address", addr)
		}
	}
	free, err := net.Listen("tcp", "127.0.0.1:0") // find a port that is free now
	if err != nil {
		t.Fatal(err)
	}
	addr := free.Addr().String()
	_ = free.Close()
	ln, err := ListenService(addr)
	if err != nil {
		t.Fatalf("loopback listener: %v", err)
	}
	_ = ln.Close()
}

// test:status-shows-drain (D-140, the server half): status carries the drain
// while keeper has the daemon drained, and nothing once it is resumed.
func TestStatusShowsDrain(t *testing.T) {
	life := &stubLife{}
	home := t.TempDir()
	now := time.Date(2026, 11, 28, 10, 0, 0, 0, time.UTC)
	writeBeat(t, home, now)
	src := Source{Work: newWork(t), Clock: clock.NewFake(now), Home: home, Loc: time.UTC, Lifecycle: life.hooks()}
	snap := func() Status {
		st, err := src.Snapshot(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		return st
	}
	if snap().Drain != nil {
		t.Fatal("status shows a drain that is not there")
	}
	life.drain = DrainInfo{Draining: true, WaitingOn: []string{"coder run r1"}, Until: now.Add(time.Hour)}
	if d := snap().Drain; d == nil || len(d.WaitingOn) != 1 || d.Ready {
		t.Fatalf("status drain: %+v", d)
	}
}

// test:status-shows-config-revision (D-161): status carries the configuration
// lines the daemon reports (revision in force, files waiting for a restart).
func TestStatusShowsConfigRevision(t *testing.T) {
	home := t.TempDir()
	now := time.Date(2026, 11, 28, 10, 0, 0, 0, time.UTC)
	writeBeat(t, home, now)
	lines := []string{"配置 revision：7", "配置已改，需重启生效（foreman restart）：runtime.toml"}
	src := Source{Work: newWork(t), Clock: clock.NewFake(now), Home: home, Loc: time.UTC, Config: func() []string { return lines }}
	st, err := src.Snapshot(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(st.Config) != 2 || st.Config[0] != lines[0] || st.Config[1] != lines[1] {
		t.Fatalf("status config: %v", st.Config)
	}
}

// test:status-shows-cache-size (D-385): status carries the cache line of each
// project the daemon reports.
func TestStatusShowsCacheSize(t *testing.T) {
	home := t.TempDir()
	now := time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC)
	writeBeat(t, home, now)
	lines := []string{"optdesk  11.2 GiB"}
	src := Source{Work: newWork(t), Clock: clock.NewFake(now), Home: home, Loc: time.UTC, Caches: func() []string { return lines }}
	st, err := src.Snapshot(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(st.Caches) != 1 || st.Caches[0] != lines[0] {
		t.Fatalf("status caches: %v", st.Caches)
	}
}

// The daemon's project-directory lines reach the status snapshot (D-565).
// test:status-shows-checkout-lines (D-565)
func TestStatusShowsCheckoutLines(t *testing.T) {
	home := t.TempDir()
	now := time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC)
	writeBeat(t, home, now)
	lines := []string{"alpha（/p/alpha）：项目目录落后 2 个提交、未更新：有未提交的改动"}
	src := Source{Work: newWork(t), Clock: clock.NewFake(now), Home: home, Loc: time.UTC, Checkouts: func() []string { return lines }}
	st, err := src.Snapshot(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(st.Checkouts) != 1 || st.Checkouts[0] != lines[0] {
		t.Fatalf("status checkouts: %v", st.Checkouts)
	}
}
