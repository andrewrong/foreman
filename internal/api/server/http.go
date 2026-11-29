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
	// Issues returns the open foreman issues (D-105 1), Chinese lines; nil
	// when none.
	Issues func() []string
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
