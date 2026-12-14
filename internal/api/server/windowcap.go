package server

import (
	"context"
	"net/http"
)

// WindowCapPath is the route a sandboxed window uses to ask the daemon to run
// a capability for it, such as Gemini (D-426).
const WindowCapPath = "/v1/window-cap" // POST WindowCapCommand

// windowCapBodyLimit caps the body of WindowCapPath: the prompt limit of a
// project is at most 1 MB, and JSON escaping may grow it.
const windowCapBodyLimit = 2 << 20

// WindowCapCommand is the body of a POST to WindowCapPath. Window is the
// calling window (FOREMAN_ROLE), Arg an optional capability argument such as a
// model name, Input the prompt.
type WindowCapCommand struct {
	Window     string `json:"window"`
	Capability string `json:"capability"`
	Arg        string `json:"arg,omitempty"`
	Input      string `json:"input"`
}

func (s Source) mountWindowCap(mux *http.ServeMux) {
	jsonPostLimit(mux, WindowCapPath, s.WindowCap != nil, windowCapBodyLimit, func(ctx context.Context, c WindowCapCommand) (string, error) {
		return s.WindowCap(ctx, c.Window, c.Capability, c.Arg, c.Input)
	})
}
