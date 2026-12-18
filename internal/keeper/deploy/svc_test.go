package deploy

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/andrewrong/foreman/internal/keeper/services"
)

// fakeSvc plays a service on loopback: it answers /health with a status code
// the test sets, and the lifecycle protocol of keeper.yaml (drain, poll,
// resume) with a state the test controls.
type fakeSvc struct {
	srv *httptest.Server

	mu         sync.Mutex
	healthCode int
	healthBody string
	draining   bool
	ready      bool // reported as ready while draining
	waitingOn  []string
	getErrors  int // the next n polls answer 500
	drains     int
	resumes    int
	ttl        int
}

func newFakeSvc(t *testing.T) *fakeSvc {
	t.Helper()
	f := &fakeSvc{healthCode: http.StatusOK, healthBody: `{"ok":true}`}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, _ *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		w.WriteHeader(f.healthCode)
		_, _ = w.Write([]byte(f.healthBody))
	})
	mux.HandleFunc("GET /lifecycle/drain", func(w http.ResponseWriter, _ *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		if f.getErrors > 0 {
			f.getErrors--
			http.Error(w, "boom", http.StatusInternalServerError)
			return
		}
		_ = json.NewEncoder(w).Encode(DrainState{Draining: f.draining, Ready: f.draining && f.ready, WaitingOn: f.waitingOn})
	})
	mux.HandleFunc("POST /lifecycle/drain", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			TTL int `json:"ttl_seconds"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.mu.Lock()
		defer f.mu.Unlock()
		f.draining, f.ttl = true, body.TTL
		f.drains++
	})
	mux.HandleFunc("POST /lifecycle/resume", func(http.ResponseWriter, *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.draining = false
		f.resumes++
	})
	f.srv = httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)
	return f
}

// addr is host:port, the shape of runtime.toml api.listen.
func (f *fakeSvc) addr() string { return f.srv.Listener.Addr().String() }

func (f *fakeSvc) set(fn func(*fakeSvc)) { f.mu.Lock(); defer f.mu.Unlock(); fn(f) }

func (f *fakeSvc) counts() (drains, resumes int, draining bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.drains, f.resumes, f.draining
}

// selfOn is the built-in foreman declaration pointed at svc, built from the
// rig's stand-in binary.
func selfOn(r *rig, svc *fakeSvc) *services.Service {
	r.t.Helper()
	s := Self(r.home, "acme/foreman", svc.addr())
	s.Build, s.Artifacts = []string{"sh", "-c", "mkdir -p bin && cp foreman bin/foreman && chmod +x bin/foreman"}, []string{"bin/foreman"} // these fixtures have no skills/ (D-522)
	SelfHooks(r.dep, s)
	r.t.Cleanup(func() { r.sup.Stop(s.Name, 0) })
	return s
}
