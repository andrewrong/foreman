package server

import (
	"context"
	"encoding/json"
	"net/http"
)

// ToolVersionsPath is the read-only table of tool versions per project (D-560):
// what the central table locks, and what each project's fetched default branch
// declares in its mise.toml.
const ToolVersionsPath = "/v1/tools/versions"

// Cell states of ToolCell.State. The page shows a Chinese text for each; a
// read failure is Unreadable and never Same or Undeclared.
const (
	CellSame       = "same"       // the declared version equals the locked one
	CellDiffers    = "differs"    // declared, and not the locked version (partial ones too)
	CellUndeclared = "undeclared" // the project's mise.toml does not declare the tool
	CellUnreadable = "unreadable" // the declaration could not be read; Detail says why
	CellUnlocked   = "unlocked"   // declared, but the table holds no version to compare
)

// ToolVersions is the answer: one row per tracked project, one column per tool.
// Fields are only ever added (the web page and the golden file depend on them).
type ToolVersions struct {
	Source    string        `json:"source"`               // where the declarations come from
	CheckedAt string        `json:"checked_at,omitempty"` // RFC 3339, the last complete upstream version check; empty before the first (D-572)
	Tools     []ToolLock    `json:"tools"`
	Projects  []ToolProject `json:"projects"`
	Warnings  []string      `json:"warnings,omitempty"`
}

// ToolLock is a column: the locked version of one tool and any upgrade seen.
type ToolLock struct {
	Tool           string `json:"tool"`
	Locked         string `json:"locked,omitempty"`
	LockedAt       string `json:"locked_at,omitempty"`       // RFC 3339
	Available      string `json:"available,omitempty"`       // a newer release, not installed
	AvailableSince string `json:"available_since,omitempty"` // RFC 3339, when it was first seen
}

// ToolProject is a row. Cells follow ToolVersions.Tools; when the project could
// not be read, Error says why and every cell is Unreadable.
type ToolProject struct {
	Project   string     `json:"project"`
	Head      string     `json:"head,omitempty"`       // the default branch commit that was read
	FetchedAt string     `json:"fetched_at,omitempty"` // RFC 3339; empty: no fetch since foremand started
	StaleNote string     `json:"stale_note,omitempty"` // set when the data may be old
	Error     string     `json:"error,omitempty"`
	Cells     []ToolCell `json:"cells"`
}

// ToolCell is one project x tool.
type ToolCell struct {
	Tool     string `json:"tool"`
	State    string `json:"state"`
	Declared string `json:"declared,omitempty"` // the version string as written
	Detail   string `json:"detail,omitempty"`   // a short reason, for the owner
}

func (s Source) toolVersionsHandler(w http.ResponseWriter, r *http.Request) {
	if s.ToolVersions == nil {
		http.Error(w, "not available", http.StatusNotImplemented)
		return
	}
	v, err := s.ToolVersions(r.Context())
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

// ToolVersionsFunc is the hook that builds the answer.
type ToolVersionsFunc func(ctx context.Context) (ToolVersions, error)
