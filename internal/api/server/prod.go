package server

import (
	"context"
	"encoding/json"
	"net/http"
)

// ProdPath is the route of the production broker (D-335): foremand executes,
// the CLI only forwards.
const ProdPath = "/v1/prod" // POST ProdRequest -> Reply{Message: output}

// ProdRequest is one `foreman prod` call.
type ProdRequest struct {
	Project string `json:"project"`
	Tool    string `json:"tool"`
	Target  string `json:"target,omitempty"`
	Stmt    string `json:"stmt,omitempty"`
	Path    string `json:"path,omitempty"`
	ToFile  bool   `json:"to_file,omitempty"` // http: the CLI writes the body to a file (D-448)
	Since   string `json:"since,omitempty"`
	Grep    string `json:"grep,omitempty"`
	Tail    int    `json:"tail,omitempty"`
	Width   int    `json:"width,omitempty"` // shot: viewport width in CSS px (D-503)
	As      string `json:"as,omitempty"`
	// Run is the run whose session socket carried the call (D-337). The server
	// sets it; it is never read from a client, so it cannot be forged.
	Run string `json:"-"`
}

// ProdHooks is what foremand offers the prod command; a nil func answers 501.
type ProdHooks struct {
	// Do runs the call and returns the (masked) output.
	Do func(ctx context.Context, r ProdRequest) (string, error)
}

func (s Source) mountProd(mux *http.ServeMux) {
	mux.HandleFunc("POST "+ProdPath, prodHandler(s.Prod, nil))
}

// prodHandler serves one ProdRequest per POST; force, when set, overwrites the
// caller fields the way the socket in use dictates.
func prodHandler(h *ProdHooks, force func(*ProdRequest)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if h == nil || h.Do == nil {
			http.Error(w, "not available", http.StatusNotImplemented)
			return
		}
		var req ProdRequest
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&req); err != nil {
			http.Error(w, "bad request: "+err.Error(), http.StatusBadRequest)
			return
		}
		if force != nil {
			force(&req)
		}
		out, err := h.Do(r.Context(), req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusConflict)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(Reply{Message: out})
	}
}
