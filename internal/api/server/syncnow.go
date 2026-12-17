package server

import (
	"context"
	"encoding/json"
	"net/http"
)

// SyncNowPath is the daemon route behind the web console's "sync now" button
// (D-506): it asks foremand to read GitHub into the mirror at once. It is the
// first operation of the audited write path web may use; internal/web has it
// on a fixed allowlist.
const SyncNowPath = "/v1/ops/sync-now"

// SyncNowCommand is the body: who asked ("web"), for the audit row.
type SyncNowCommand struct {
	Source string `json:"source"`
}

// SyncNowReply is the answer. Allowed means the next mirror pass reads GitHub
// whatever its own schedule says; otherwise Reason says why and
// RetryAfterSeconds how long until a call is allowed.
type SyncNowReply struct {
	Allowed           bool   `json:"allowed"`
	Message           string `json:"message,omitempty"`
	Reason            string `json:"reason,omitempty"`
	RetryAfterSeconds int    `json:"retry_after_seconds,omitempty"`
}

// SyncNowHook runs the operation: rate limit, audit row, request the sync.
type SyncNowHook func(ctx context.Context, source string) SyncNowReply

func (s Source) mountSyncNow(mux *http.ServeMux) {
	mux.HandleFunc("POST "+SyncNowPath, func(w http.ResponseWriter, r *http.Request) {
		if s.SyncNow == nil {
			http.Error(w, "not available", http.StatusNotImplemented)
			return
		}
		var c SyncNowCommand
		if r.ContentLength != 0 {
			if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&c); err != nil {
				http.Error(w, "bad request: "+err.Error(), http.StatusBadRequest)
				return
			}
		}
		rep := s.SyncNow(r.Context(), c.Source)
		w.Header().Set("Content-Type", "application/json")
		if !rep.Allowed {
			w.WriteHeader(http.StatusTooManyRequests)
		}
		_ = json.NewEncoder(w).Encode(rep)
	})
}
