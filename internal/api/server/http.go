package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/store/sqlite"
)

// StatusPath is the route of the status snapshot.
const StatusPath = "/v1/status"

// Routes of the commands (D-110 3). Resume and Cancel take a Command body.
const (
	ResumePath    = "/v1/resume"
	CancelPath    = "/v1/cancel"
	ResumeAllPath = "/v1/resume-all"
	ReqAddPath    = "/v1/req-add" // D-124 ②: body AddCommand
	OnboardPath   = "/v1/onboard" // OB-4..OB-8 now: body Command with Project
)

// AddCommand is the body of a POST to ReqAddPath: a requirement of a
// tracking-only project, from a title alone.
type AddCommand struct {
	Project string `json:"project"`
	Title   string `json:"title"`
}

// Command is the body of a POST to ResumePath or CancelPath.
type Command struct {
	Req string `json:"req"`
	// Project is the project of an onboard command.
	Project string `json:"project,omitempty"`
}

// Reply is the body of a successful command.
type Reply struct {
	Message string `json:"message"`
}

// SocketName is the socket file inside FOREMAN_HOME/db (D-095).
const SocketName = "foreman.sock"

// maxSocketPath is the longest unix socket path macOS accepts (sun_path is
// 104 bytes including the terminator).
const maxSocketPath = 103

// SocketPath is FOREMAN_HOME/db/foreman.sock. db/ is denyRead + denyWrite for
// sandboxed sessions and mode 0700, so the socket is not reachable from them.
func SocketPath(home string) string { return filepath.Join(home, "db", SocketName) }

// Source is what the daemon serves from.
type Source struct {
	Work  *sqlite.DB
	Clock clock.Clock
	Home  string
	// Startup returns the D-047 check lines of this start.
	Startup func() []string
	// Health returns the status lines of the projects whose health check
	// failed (D-104); nil when none.
	Health func() []string
	// Config returns the configuration lines of status (D-161): the revision
	// in force, a refused edit, files that wait for a restart; nil when the
	// daemon follows no config files.
	Config func() []string
	// Issues returns the open foreman issues (D-105 1), Chinese lines; nil
	// when none.
	Issues func() []string
	// Breaker returns why the global circuit breaker is open (D-110 1), "" when
	// it is closed.
	Breaker func() string
	// Resources returns the shared-resource levels and alerts (D-120 2); nil
	// when the daemon has none to show.
	Resources func(ctx context.Context) *Resources
	// Resume and Cancel answer a requirement's open hold ask with resume or
	// drop (D-110 3); ResumeAll closes the breaker. Each returns the line
	// to show the caller; an error is a refusal. A nil func answers 501.
	Resume, Cancel func(ctx context.Context, req string) (string, error)
	ResumeAll      func(ctx context.Context) (string, error)
	// ReqAdd creates a requirement of a tracking-only project (D-124 ②) and
	// returns the line to show the caller; nil answers 501.
	ReqAdd func(ctx context.Context, project, title string) (string, error)
	// Onboard runs the onboarding privacy checks of a project now and returns
	// the report by OB id (D-127); nil answers 501. OnboardLines are the failed
	// or unconfirmed items shown by status.
	Onboard      func(ctx context.Context, project string) (string, error)
	OnboardLines func() []string
	// Tracking lists the tracking-only projects: their requirements have no
	// steps, so their phase reads "tracking" instead of the derived one.
	Tracking func() []string
	// Keeper is what the keeper process calls (D-136); nil answers 501.
	Keeper *KeeperHooks
	// Lifecycle answers keeper on the loopback listener (ServiceHandler) and
	// feeds the drain line of status (D-140); nil answers 501 there.
	Lifecycle *LifecycleHooks
	// Alive tells whether the process a Run recorded is still that session.
	Alive func(pid int, start string) bool
	// Loc decides "today" and "this week"; nil means time.Local.
	Loc *time.Location
}

// Snapshot builds the Status the daemon serves.
func (s Source) Snapshot(ctx context.Context) (Status, error) {
	loc := s.Loc
	if loc == nil {
		loc = time.Local
	}
	now := s.Clock.Now()
	st, err := Collect(ctx, s.Work, now, loc)
	if err != nil {
		return Status{}, err
	}
	st.ProbeSessions(s.Alive)
	st.ProbeLaunch(s.Home)
	st.HeartbeatAt, err = ReadHeartbeat(s.Home)
	if err != nil {
		return Status{}, err
	}
	st.Daemon = DaemonUp
	if st.HeartbeatAt.IsZero() || now.Sub(st.HeartbeatAt) > HeartbeatStale {
		st.Daemon = DaemonStalled
	}
	st.StartupKnown = true
	if s.Startup != nil {
		st.Startup = s.Startup()
	}
	if s.Health != nil {
		st.Health = s.Health()
	}
	if s.Issues != nil {
		st.Issues = s.Issues()
	}
	if s.Config != nil {
		st.Config = s.Config()
	}
	if s.Breaker != nil {
		st.Breaker = s.Breaker()
	}
	if s.Resources != nil {
		st.Resources = s.Resources(ctx)
	}
	if s.OnboardLines != nil {
		st.Onboarding = s.OnboardLines()
	}
	if s.Tracking != nil {
		markTracking(&st, s.Tracking())
	}
	if s.Lifecycle != nil {
		if d := s.Lifecycle.State(); d.Draining {
			st.Drain = &d
		}
	}
	return st, nil
}

// Handler is the API's http.Handler.
func (s Source) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET "+StatusPath, func(w http.ResponseWriter, r *http.Request) {
		st, err := s.Snapshot(r.Context())
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(st)
	})
	post := func(path string, do func(ctx context.Context, req string) (string, error)) {
		mux.HandleFunc("POST "+path, func(w http.ResponseWriter, r *http.Request) {
			if do == nil {
				http.Error(w, "not available", http.StatusNotImplemented)
				return
			}
			var c Command
			if r.ContentLength != 0 {
				if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&c); err != nil {
					http.Error(w, "bad request: "+err.Error(), http.StatusBadRequest)
					return
				}
			}
			msg, err := do(r.Context(), c.Req)
			if err != nil {
				http.Error(w, err.Error(), http.StatusConflict)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(Reply{Message: msg})
		})
	}
	mux.HandleFunc("POST "+ReqAddPath, func(w http.ResponseWriter, r *http.Request) {
		if s.ReqAdd == nil {
			http.Error(w, "not available", http.StatusNotImplemented)
			return
		}
		var c AddCommand
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&c); err != nil {
			http.Error(w, "bad request: "+err.Error(), http.StatusBadRequest)
			return
		}
		msg, err := s.ReqAdd(r.Context(), c.Project, c.Title)
		if err != nil {
			http.Error(w, err.Error(), http.StatusConflict)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(Reply{Message: msg})
	})
	mux.HandleFunc("POST "+OnboardPath, func(w http.ResponseWriter, r *http.Request) {
		if s.Onboard == nil {
			http.Error(w, "not available", http.StatusNotImplemented)
			return
		}
		var c Command
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&c); err != nil {
			http.Error(w, "bad request: "+err.Error(), http.StatusBadRequest)
			return
		}
		msg, err := s.Onboard(r.Context(), c.Project)
		if err != nil {
			http.Error(w, err.Error(), http.StatusConflict)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(Reply{Message: msg})
	})
	s.mountKeeper(mux)
	post(ResumePath, s.Resume)
	post(CancelPath, s.Cancel)
	var all func(ctx context.Context, _ string) (string, error)
	if s.ResumeAll != nil {
		all = func(ctx context.Context, _ string) (string, error) { return s.ResumeAll(ctx) }
	}
	post(ResumeAllPath, all)
	return mux
}

// Listen binds the API socket under home with mode 0600. The caller holds
// the store directory lock, so a socket file left by a dead daemon is stale
// and is replaced.
func Listen(home string) (net.Listener, error) {
	path := SocketPath(home)
	if len(path) > maxSocketPath {
		return nil, fmt.Errorf("api socket path is %d bytes, over the %d limit: %s", len(path), maxSocketPath, path)
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	ln, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(path, 0o600); err != nil {
		_ = ln.Close()
		return nil, err
	}
	return ln, nil
}

// Serve serves h on ln until ctx is done, then shuts down and returns.
func Serve(ctx context.Context, ln net.Listener, h http.Handler) error {
	srv := &http.Server{Handler: h, ReadHeaderTimeout: 10 * time.Second}
	done := make(chan struct{})
	go func() {
		<-ctx.Done()
		sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(sctx)
		close(done)
	}()
	err := srv.Serve(ln)
	if errors.Is(err, http.ErrServerClosed) {
		<-done
		return nil
	}
	return err
}
