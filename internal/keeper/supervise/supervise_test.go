package supervise

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
)

// TestMain turns the test binary into the fake service the tests supervise.
func TestMain(m *testing.M) {
	switch mode := os.Getenv("SUPERVISE_HELPER"); {
	case mode == "":
		os.Exit(m.Run())
	case mode == "block":
		<-time.After(time.Hour) // hang-guard
	case mode == "ignore-term":
		signal.Ignore(syscall.SIGTERM)
		<-time.After(time.Hour) // hang-guard
	case strings.HasPrefix(mode, "exit:"):
		n, _ := strconv.Atoi(strings.TrimPrefix(mode, "exit:"))
		os.Exit(n)
	}
}

func spec(t *testing.T, name, mode string) Spec {
	t.Helper()
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "current"), 0o755); err != nil {
		t.Fatal(err)
	}
	return Spec{Name: name, Dir: dir, Run: []string{os.Args[0]}, Env: map[string]string{"SUPERVISE_HELPER": mode}, LogMax: 1 << 20}
}

func newSup() (*Supervisor, *clock.Fake, *[]string) {
	clk := clock.NewFake(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	var mu sync.Mutex
	var notes []string
	return &Supervisor{Clock: clk, Notify: func(s string) { mu.Lock(); notes = append(notes, s); mu.Unlock() }}, clk, &notes
}

func TestKeeperAdoptsRunningService(t *testing.T) {
	t.Parallel()
	sp := spec(t, "svc", "block")
	first, _, _ := newSup()
	if err := first.Start(sp, false); err != nil {
		t.Fatal(err)
	}
	pid, ok := first.Running("svc")
	if !ok {
		t.Fatal("service not running")
	}
	// A restarted keeper is a new Supervisor with no memory but pid.json.
	second, _, notes := newSup()
	if !second.Adopt(sp) {
		t.Fatal("running service not adopted")
	}
	second.Reconcile(context.Background(), []Spec{sp})
	if got, ok := second.Running("svc"); !ok || got != pid {
		t.Fatalf("after reconcile pid = %d (running %v), want the adopted %d", got, ok, pid)
	}
	if len(*notes) != 0 {
		t.Fatalf("unexpected notices: %v", *notes)
	}
	pg, err := syscall.Getpgid(pid)
	if err != nil || pg != pid {
		t.Fatalf("child group = %d (%v), want its own group %d", pg, err, pid)
	}
	second.Stop("svc", 5*time.Second)
	if _, ok := second.Running("svc"); ok {
		t.Fatal("adopted service survived Stop")
	}
}

func TestSuperviseDoesNotAdoptDeadOrRecycled(t *testing.T) {
	t.Parallel()
	sp := spec(t, "svc", "block")
	if err := writePid(sp.Dir, PidFile{Pid: os.Getpid(), StartTime: "Mon Jan  1 00:00:00 2001"}); err != nil {
		t.Fatal(err)
	}
	s, _, _ := newSup()
	if s.Adopt(sp) {
		t.Fatal("adopted a pid whose start time differs")
	}
}

func TestSuperviseStopKillsGroupAfterGrace(t *testing.T) {
	t.Parallel()
	sp := spec(t, "svc", "ignore-term")
	s, _, _ := newSup()
	s.Pause = func(time.Duration) {} // polls spin without real waiting
	if err := s.Start(sp, false); err != nil {
		t.Fatal(err)
	}
	s.Stop("svc", 0)
	if _, ok := s.Running("svc"); ok {
		t.Fatal("service ignoring SIGTERM survived")
	}
}

func TestSuperviseCrashCap(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	var c Crashes
	for i := range MaxRestarts {
		if c.Exited(now.Add(time.Duration(i)*time.Second), false) {
			t.Fatalf("exit %d is within the cap", i+1)
		}
	}
	if !c.Exited(now.Add(5*time.Second), false) {
		t.Fatal("exit past the cap did not give up")
	}
	var w Crashes
	for i := range MaxRestarts {
		w.Exited(now.Add(time.Duration(i)*time.Second), false)
	}
	if w.Exited(now.Add(Window+time.Minute), false) {
		t.Fatal("exits older than the window counted")
	}
	var f Crashes
	for range 20 {
		if f.Exited(now, true) {
			t.Fatal("free exits counted")
		}
	}
}

func TestSuperviseRestartsUntilCap(t *testing.T) {
	t.Parallel()
	sp := spec(t, "svc", "exit:1")
	s, _, notes := newSup()
	ctx := context.Background()
	wait := func() { <-s.procs["svc"].done }
	for range MaxRestarts + 1 { // start, then the allowed restarts
		s.Reconcile(ctx, []Spec{sp})
		wait()
	}
	pid := s.procs["svc"].pid.Pid
	s.Reconcile(ctx, []Spec{sp}) // the exit past the cap is noted
	if s.procs["svc"].pid.Pid != pid || len(*notes) != 1 {
		t.Fatalf("restarted past the cap, notes %v", *notes)
	}
	if _, ok := ReadGaveUp(sp.Dir); !ok {
		t.Fatal("give-up not recorded")
	}
}

func TestSuperviseFreshExit75IsFree(t *testing.T) {
	t.Parallel()
	sp := spec(t, "svc", "exit:75")
	s, _, notes := newSup()
	ctx := context.Background()
	if err := s.Start(sp, true); err != nil {
		t.Fatal(err)
	}
	<-s.procs["svc"].done
	s.Reconcile(ctx, []Spec{sp})
	if len(s.procs["svc"].crashes.exits) != 0 || len(*notes) != 0 {
		t.Fatal("exit 75 of a fresh version was counted")
	}
}

func TestSuperviseHealthAnsweringMeansNotStarted(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {}))
	defer srv.Close()
	sp := spec(t, "svc", "block")
	sp.Health = srv.URL
	s, _, _ := newSup()
	s.Reconcile(context.Background(), []Spec{sp})
	if _, ok := s.Running("svc"); ok {
		t.Fatal("started a service whose health URL already answers")
	}
}

func TestSuperviseOwnerStoppedStaysDown(t *testing.T) {
	t.Parallel()
	sp := spec(t, "svc", "block")
	if err := os.MkdirAll(sp.runDir(), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(sp.StoppedMarker(), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	s, _, _ := newSup()
	s.Reconcile(context.Background(), []Spec{sp})
	if _, ok := s.Running("svc"); ok {
		t.Fatal("started an owner-stopped service")
	}
}

func TestSuperviseLogRotation(t *testing.T) {
	t.Parallel()
	p := filepath.Join(t.TempDir(), "x.log")
	if err := os.WriteFile(p, []byte(strings.Repeat("a", 100)), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := RotateFile(p, 200); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(p + ".1"); err == nil {
		t.Fatal("rotated under the limit")
	}
	if err := RotateFile(p, 50); err != nil {
		t.Fatal(err)
	}
	old, _ := os.ReadFile(p + ".1")
	cur, _ := os.ReadFile(p)
	if len(old) != 100 || len(cur) != 0 {
		t.Fatalf("rotated %d bytes, current %d", len(old), len(cur))
	}
}

func TestSuperviseWritesLogAndPidFile(t *testing.T) {
	t.Parallel()
	sp := spec(t, "svc", "exit:0")
	s, _, _ := newSup()
	if err := s.Start(sp, false); err != nil {
		t.Fatal(err)
	}
	<-s.procs["svc"].done
	fi, err := os.Stat(sp.LogPath())
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("log: %v %v", fi, err)
	}
	pf, ok, err := ReadPid(sp.Dir)
	if err != nil || !ok || pf.Pid != s.procs["svc"].pid.Pid {
		t.Fatalf("pid.json: %+v %v %v", pf, ok, err)
	}
}

func TestSuperviseHealthyReadsTheStatusLine(t *testing.T) {
	t.Parallel()
	ok := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {}))
	defer ok.Close()
	sick := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { http.Error(w, "no", 500) }))
	defer sick.Close()
	ctx := context.Background()
	if !Healthy(ctx, ok.URL+"/health") || Healthy(ctx, sick.URL) {
		t.Fatal("2xx must be healthy and 5xx not")
	}
	if Healthy(ctx, "http://example.com/health") || Healthy(ctx, "http://127.0.0.1:1/") {
		t.Fatal("a foreign host or a closed port is not healthy")
	}
}

// test:health-probe-accepts-redirect (D-487): 200..399 is healthy, 4xx, 5xx
// and transport errors are not; the redirect target (a closed port here) is
// never followed.
func TestHealthProbeAcceptsRedirect(t *testing.T) {
	t.Parallel()
	status := func(code int) string {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			if code >= 300 && code < 400 {
				w.Header().Set("Location", "http://127.0.0.1:1/login")
			}
			w.WriteHeader(code)
		}))
		t.Cleanup(srv.Close)
		return srv.URL
	}
	ctx := context.Background()
	for code, want := range map[int]bool{200: true, 204: true, 302: true, 301: true, 399: true, 404: false, 500: false} {
		if got := Healthy(ctx, status(code)); got != want {
			t.Errorf("status %d: healthy = %v, want %v", code, got, want)
		}
	}
	if Healthy(ctx, "http://127.0.0.1:1/") {
		t.Error("a closed port is not healthy")
	}
}

func TestSuperviseRestartsUnhealthyService(t *testing.T) {
	t.Parallel()
	var sick atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if sick.Load() {
			http.Error(w, "no", 500)
		}
	}))
	defer srv.Close()
	sp := spec(t, "svc", "block")
	sp.Health, sp.RestartUnhealthy = srv.URL, 5*time.Minute
	s, clk, notes := newSup()
	t.Cleanup(func() { s.Stop("svc", 0) })
	ctx := context.Background()
	if err := s.Start(sp, false); err != nil {
		t.Fatal(err)
	}
	pid0, _ := s.Running("svc")
	step := func(d time.Duration) int {
		clk.Advance(d)
		s.Reconcile(ctx, []Spec{sp})
		pid, _ := s.Running("svc")
		return pid
	}

	if step(time.Minute) != pid0 {
		t.Fatal("restarted a healthy service")
	}
	sick.Store(true)
	step(0) // failures start counting
	if step(4*time.Minute) != pid0 {
		t.Fatal("restarted before restart_unhealthy elapsed")
	}
	sick.Store(false)
	step(time.Minute) // a pass resets the clock
	sick.Store(true)
	step(0)
	if step(4*time.Minute) != pid0 {
		t.Fatal("a healthy answer in between did not reset the failure time")
	}
	pid1 := step(time.Minute)
	if pid1 == pid0 || pid1 == 0 {
		t.Fatalf("not restarted after 5m of failures (pid %d)", pid1)
	}
	step(0)
	pid2 := step(5 * time.Minute)
	if pid2 == pid1 || pid2 == 0 {
		t.Fatal("second restart missing")
	}
	step(0)
	if step(5*time.Minute) != pid2 {
		t.Fatal("third restart within an hour must not happen")
	}
	step(0)
	if pid3 := step(50 * time.Minute); pid3 == pid2 {
		t.Fatal("restarts allowed again once the hour has passed")
	}
	if len(*notes) < 3 {
		t.Fatalf("restarts not announced: %v", *notes)
	}
}

// Answers is true for any HTTP response, also an unhealthy one: a listener that
// says 503 still holds the port.
func TestSuperviseAnswersAnyStatus(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusServiceUnavailable) }))
	url := srv.URL
	if !Answers(context.Background(), url) || Healthy(context.Background(), url) {
		t.Fatal("a 503 listener must answer but not be healthy")
	}
	srv.Close()
	if Answers(context.Background(), url) {
		t.Fatal("nothing listens any more")
	}
	if Answers(context.Background(), "http://example.invalid/") {
		t.Fatal("only loopback is probed")
	}
}
