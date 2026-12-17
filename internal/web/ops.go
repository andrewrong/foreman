package web

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/andrewrong/foreman/internal/api/client"
)

// operations is the POST allowlist (D-506): web path to daemon path and the
// body the daemon is sent. The page's own body is never forwarded, so a page
// cannot choose an argument or pose as another source; the daemon audits the
// call with source "web". Adding an operation is a decision, not a prefix.
func operations() map[string]struct{ upstream, body string } {
	return map[string]struct{ upstream, body string }{
		"/api/v1/ops/sync-now": {"/v1/ops/sync-now", `{"source":"web"}`},
	}
}

// operate is POST /api/*: only allowlisted operations reach the daemon. The
// daemon answers 200 (done) or 429 (refused, with a reason and a wait); both
// come back with the daemon's body in the envelope, so the page can show them.
func (s *Server) operate(w http.ResponseWriter, r *http.Request) {
	op, ok := operations()[r.URL.Path]
	if !ok {
		http.NotFound(w, r)
		return
	}
	status, body, err := client.Post(r.Context(), s.o.Socket, op.upstream, []byte(op.body))
	switch {
	case errors.Is(err, client.ErrUnreachable):
		reply(w, http.StatusServiceUnavailable, s.envelope(false, nil, "foremand 未运行"))
	case err != nil:
		reply(w, http.StatusInternalServerError, s.envelope(false, nil, err.Error()))
	case (status != http.StatusOK && status != http.StatusTooManyRequests) || !json.Valid(body):
		reply(w, http.StatusBadGateway, s.envelope(true, nil, "daemon answered "+http.StatusText(status)))
	default:
		reply(w, status, s.envelope(true, json.RawMessage(body), ""))
	}
}
