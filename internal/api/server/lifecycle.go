package server

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"time"

	"github.com/andrewrong/foreman/internal/config/schema"
)

// Routes of the service protocol keeper speaks (D-140). They are served on the
// loopback TCP listener only, never on the Unix socket mux, and that listener
// serves nothing else.
const (
	HealthPath         = "/health"
	LifecycleDrainPath = "/lifecycle/drain"
	LifecycleResume    = "/lifecycle/resume"
)

// Drain ttl bounds: a POST without ttl_seconds gets DefaultDrainTTL, and no
// request holds a drain longer than MaxDrainTTL.
const (
	DefaultDrainTTL = 135 * time.Minute
	MaxDrainTTL     = 24 * time.Hour
)

// DrainInfo is the body of GET /lifecycle/drain and the drain part of Status.
// Draining false means no drain is in effect; Ready means it is and nothing is
// running, so keeper may replace the daemon. WaitingOn names what is still
// running (for the owner), Until is when an unrenewed drain lifts itself.
type DrainInfo struct {
	Draining  bool      `json:"draining"`
	Ready     bool      `json:"ready"`
	WaitingOn []string  `json:"waiting_on,omitempty"`
	Until     time.Time `json:"until,omitzero"`
	// Grace is how long a running session may go on before the drain ends it
	// (it resumes after the switch).
	Grace time.Duration `json:"grace,omitempty"`
}

// HealthInfo is the body of GET /health: 200 with OK true, or 503 with the
// reason. keeper reads only the status code.
type HealthInfo struct {
	OK     bool   `json:"ok"`
	Reason string `json:"reason,omitempty"`
	// Stalled marks a 503 caused by a scheduler loop that stopped ticking: the
	// service handler saves the goroutine stacks before keeper restarts the
	// daemon (D-587). Not part of the body.
	Stalled bool `json:"-"`
}

// LifecycleHooks is what the daemon answers on the service protocol. Health
// reports whether the daemon is working; Drain starts a drain that lifts
// itself after ttl; State reports it; Resume lifts it now.
type LifecycleHooks struct {
	Health func() HealthInfo
	Drain  func(ttl time.Duration)
	State  func() DrainInfo
	Resume func()
}

// ServiceHandler is the handler of the loopback listener: /health and
// /lifecycle/* and nothing of the status or command API (D-140). A nil
// Lifecycle answers 501.
func (s Source) ServiceHandler() http.Handler {
	mux := http.NewServeMux()
	h := s.Lifecycle
	route := func(pattern string, ok func(w http.ResponseWriter, r *http.Request)) {
		mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			if h == nil {
				http.Error(w, "not available", http.StatusNotImplemented)
				return
			}
			ok(w, r)
		})
	}
	reply := func(w http.ResponseWriter, code int, v any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(v)
	}
	var dumper stallDumper
	route("GET "+HealthPath, func(w http.ResponseWriter, _ *http.Request) {
		in := h.Health()
		dumper.observe(s, in)
		if in.OK {
			reply(w, http.StatusOK, in)
			return
		}
		reply(w, http.StatusServiceUnavailable, in)
	})
	route("GET "+LifecycleDrainPath, func(w http.ResponseWriter, _ *http.Request) { reply(w, http.StatusOK, h.State()) })
	route("POST "+LifecycleDrainPath, func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			TTLSeconds int `json:"ttl_seconds"`
		}
		if r.ContentLength != 0 {
			if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&body); err != nil {
				http.Error(w, "bad request: "+err.Error(), http.StatusBadRequest)
				return
			}
		}
		ttl := time.Duration(body.TTLSeconds) * time.Second
		if ttl <= 0 {
			ttl = DefaultDrainTTL
		}
		h.Drain(min(ttl, MaxDrainTTL))
		reply(w, http.StatusOK, h.State())
	})
	route("POST "+LifecycleResume, func(w http.ResponseWriter, _ *http.Request) {
		h.Resume()
		reply(w, http.StatusOK, h.State())
	})
	return mux
}

// ListenService binds the loopback TCP listener of the service protocol; addr
// must be a loopback host:port (runtime.toml api.listen).
func ListenService(addr string) (net.Listener, error) {
	if err := schema.CheckLoopbackListen(addr); err != nil {
		return nil, fmt.Errorf("api.listen: %w", err)
	}
	return net.Listen("tcp", addr)
}
