// Package web is the Go side of the web console (D-490): a separate process
// (foreman web) behind external tailnet forwarding that
//
//   - serves the embedded SPA (or a "not built" page),
//   - passes an allowlist of GETs through to foremand's Unix socket,
//   - builds /api/services from the keeper's state files, read-only,
//   - says on /healthz/keeper whether keeper is doing its rounds (D-728).
//
// It imports no forge or harness (test:web-no-github-import) and never writes.
// Every /api answer is an Envelope: generated_at, the build id of this binary,
// daemon.up, and the payload in data. The view API is additive-only: a field
// is never renamed or removed, slices are [] never null, times are RFC3339.
package web

import (
	"encoding/json"
	"errors"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"strings"
	"time"

	"github.com/andrewrong/foreman/internal/api/client"
	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/keeper/peek"
	webui "github.com/andrewrong/foreman/web"
)

// Options configure the handler; cmd/foreman fills them from config.
type Options struct {
	Home   string // FOREMAN_HOME: the keeper's files are read from here
	Socket string // foremand's Unix socket
	Build  string // build id of this binary, shown in every envelope
	Clock  clock.Clock
	// Targets are the keeper's declared services (name and directory); the
	// directories under <home>/services are added by peek.Discover.
	Targets func() []peek.Target
	// Probe overrides the process liveness probe (tests); nil uses ps.
	Probe func(pid int, start string) string
	// Assets overrides where the SPA comes from (tests); nil uses the embedded
	// web/dist, which is only there after `pnpm build`.
	Assets func() (fsys fs.FS, built bool)
}

// Envelope is the body of every /api answer. Data is the daemon's own JSON for
// a passthrough, null when the daemon is unreachable.
type Envelope struct {
	GeneratedAt string          `json:"generated_at"`
	Build       string          `json:"build"`
	Daemon      Daemon          `json:"daemon"`
	Data        json.RawMessage `json:"data"`
	Error       string          `json:"error,omitempty"`
}

// Daemon is whether foremand answered on its socket.
type Daemon struct {
	Up bool `json:"up"`
}

// passthrough is the GET allowlist: web path to daemon path, exact matches
// only. No query string is forwarded except the validated id of requirementPath.
// Adding a route is a decision, not a prefix.
func passthrough() map[string]string {
	return map[string]string{
		"/api/v1/status":              "/v1/status",
		"/api/v1/requirements/recent": "/v1/requirements/recent", // D-497
		requirementPath:               "/v1/requirement",         // D-497
		"/api/prs":                    "/v1/prs",                 // D-494
		"/api/v1/web-audit":           "/v1/web-audit",           // D-507
		"/api/v1/tools/versions":      "/v1/tools/versions",      // D-560
	}
}

// requirementPath is the one allowlisted path that takes a query: ?id=<id>.
const requirementPath = "/api/v1/requirement"

// reqID is what a requirement id may look like (R-<project>-<n>); anything else
// never reaches the daemon.
var reqID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

// Server is the handler.
type Server struct {
	o Options
}

// New returns the guarded handler.
func New(o Options) http.Handler {
	s := &Server{o: o}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("ok\n")) })
	mux.HandleFunc("GET /healthz/keeper", s.keeperHealth) // D-728
	mux.HandleFunc("/healthz/", http.NotFound)            // D-729: no page for an unknown probe
	mux.HandleFunc("GET /api/services", s.services)
	mux.HandleFunc("GET /api/services/history", s.history)
	mux.HandleFunc("GET /api/", s.proxy)
	mux.HandleFunc("POST /api/", s.operate) // D-506
	mux.HandleFunc("/api/", func(w http.ResponseWriter, _ *http.Request) { http.NotFound(w, nil) })
	mux.HandleFunc("/", s.static)
	return s.guard(mux)
}

func (s *Server) envelope(up bool, data json.RawMessage, errText string) Envelope {
	if data == nil {
		data = json.RawMessage("null")
	}
	return Envelope{GeneratedAt: s.o.Clock.Now().UTC().Format(time.RFC3339), Build: s.o.Build, Daemon: Daemon{Up: up}, Data: data, Error: errText}
}

func reply(w http.ResponseWriter, code int, e Envelope) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(e)
}

// proxy is GET /api/*: only the allowlisted paths reach the daemon.
func (s *Server) proxy(w http.ResponseWriter, r *http.Request) {
	upstream, ok := passthrough()[r.URL.Path]
	if !ok {
		http.NotFound(w, r)
		return
	}
	if r.URL.Path == requirementPath {
		id := r.URL.Query().Get("id")
		if !reqID.MatchString(id) {
			reply(w, http.StatusBadRequest, s.envelope(true, nil, "bad requirement id"))
			return
		}
		upstream += "?id=" + url.QueryEscape(id)
	}
	status, body, err := client.Get(r.Context(), s.o.Socket, upstream)
	switch {
	case errors.Is(err, client.ErrUnreachable):
		reply(w, http.StatusOK, s.envelope(false, nil, ""))
	case err != nil:
		reply(w, http.StatusInternalServerError, s.envelope(false, nil, err.Error()))
	case status != http.StatusOK:
		reply(w, http.StatusBadGateway, s.envelope(true, nil, "daemon answered "+http.StatusText(status)))
	case !json.Valid(body):
		reply(w, http.StatusBadGateway, s.envelope(true, nil, "daemon answered a non-JSON body"))
	default:
		reply(w, http.StatusOK, s.envelope(true, json.RawMessage(body), ""))
	}
}

// services is GET /api/services: the keeper's files, read-only. daemon.up is a
// dial of the socket; the files are read whether or not foremand is up.
func (s *Server) services(w http.ResponseWriter, _ *http.Request) {
	var declared []peek.Target
	if s.o.Targets != nil {
		declared = s.o.Targets()
	}
	snap := peek.Reader{Home: s.o.Home, Probe: s.o.Probe}.Read(peek.Discover(s.o.Home, declared))
	data, err := json.Marshal(snap)
	if err != nil {
		reply(w, http.StatusInternalServerError, s.envelope(false, nil, err.Error()))
		return
	}
	reply(w, http.StatusOK, s.envelope(s.daemonUp(), data, ""))
}

// history is GET /api/services/history (D-493): per service, the failure
// episodes of the last peek.HistoryWindow from the keeper's health history.
func (s *Server) history(w http.ResponseWriter, _ *http.Request) {
	var declared []peek.Target
	if s.o.Targets != nil {
		declared = s.o.Targets()
	}
	hs := peek.Reader{Home: s.o.Home}.History(peek.Discover(s.o.Home, declared), s.o.Clock.Now())
	data, err := json.Marshal(struct {
		WindowDays int            `json:"window_days"`
		Services   []peek.History `json:"services"`
	}{int(peek.HistoryWindow.Hours() / 24), hs})
	if err != nil {
		reply(w, http.StatusInternalServerError, s.envelope(false, nil, err.Error()))
		return
	}
	reply(w, http.StatusOK, s.envelope(s.daemonUp(), data, ""))
}

func (s *Server) daemonUp() bool {
	c, err := net.DialTimeout("unix", s.o.Socket, 2*time.Second)
	if err != nil {
		return false
	}
	_ = c.Close()
	return true
}

// static serves the built SPA; a path with no such file gets index.html (the
// SPA's own routes). Without a build every path gets the "not built" page.
func (s *Server) static(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPost {
		http.NotFound(w, r)
		return
	}
	assets := s.o.Assets
	if assets == nil {
		assets = webui.Dist
	}
	dist, built := assets()
	if !built {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write(webui.Unbuilt())
		return
	}
	name := strings.TrimPrefix(path.Clean(r.URL.Path), "/")
	if name == "" {
		name = "index.html"
	}
	if st, err := fs.Stat(dist, name); err != nil || st.IsDir() {
		name = "index.html"
	}
	http.ServeFileFS(w, r, dist, name)
}
