package server

import (
	"context"
	"net/http"
)

// WindowNotePath is the route foreman answer uses to tell a project's
// requirement windows what was decided in the owner's name (D-421).
const WindowNotePath = "/v1/window-note" // POST WindowNoteCommand

// WindowNoteCommand is the body of a POST to WindowNotePath. From is the
// sending window (FOREMAN_CALLER).
type WindowNoteCommand struct {
	Project string `json:"project"`
	From    string `json:"from"`
	Text    string `json:"text"`
}

func (s Source) mountWindowNote(mux *http.ServeMux) {
	jsonPost(mux, WindowNotePath, s.WindowNote != nil, func(ctx context.Context, c WindowNoteCommand) (string, error) {
		return s.WindowNote(ctx, c.Project, c.From, c.Text)
	})
}
