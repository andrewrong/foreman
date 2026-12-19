package server

import (
	"context"
	"net/http"
)

// ToolsPath is `foreman tools` (D-537): list the central tool version table or
// set one tool's version by hand.
const ToolsPath = "/v1/tools"

// ToolsCommand is the body: Op is "list" or "set"; Tool and Version belong to set.
type ToolsCommand struct {
	Op      string `json:"op"`
	Tool    string `json:"tool,omitempty"`
	Version string `json:"version,omitempty"`
}

func (s Source) mountTools(mux *http.ServeMux) {
	jsonPost(mux, ToolsPath, s.Tools != nil, func(ctx context.Context, c ToolsCommand) (string, error) {
		return s.Tools(ctx, c.Op, c.Tool, c.Version)
	})
}
