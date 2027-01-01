package web

import (
	"io"
	"net/http"
	"time"

	"github.com/andrewrong/foreman/internal/keeper/peek"
)

// keeperHealth is GET /healthz/keeper (D-728): 200 while keeper runs and its
// next round is not overdue, else 503. Anything that cannot be read is 503.
// The body holds only the reason and the times.
func (s *Server) keeperHealth(w http.ResponseWriter, _ *http.Request) {
	code, body := s.keeperVerdict()
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	_, _ = io.WriteString(w, body+"\n")
}

func (s *Server) keeperVerdict() (int, string) {
	const bad = http.StatusServiceUnavailable
	switch peek.KeeperState(s.o.Home) {
	case peek.KeeperRunning:
	case peek.KeeperNotRunning:
		return bad, "keeper not running"
	default:
		return bad, "keeper state unreadable"
	}
	r, ok := peek.ReadRound(s.o.Home)
	if !ok {
		return bad, "keeper round record missing or unreadable"
	}
	stamp := func(t time.Time) string { return t.UTC().Format(time.RFC3339) }
	last := "no round finished yet"
	if !r.At.IsZero() {
		last = "last round " + stamp(r.At)
	}
	if s.o.Clock.Now().After(r.Due) {
		return bad, "keeper stalled: " + last + ", was due " + stamp(r.Due)
	}
	return http.StatusOK, "keeper ok: " + last + ", next due " + stamp(r.Due)
}
