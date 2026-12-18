package server

import (
	"context"
	"net/http"
)

// Routes of the notes windows leave for the main window (D-378).
const (
	NoteAddPath  = "/v1/note-add"  // POST NoteAddCommand
	NoteListPath = "/v1/note-list" // POST Command (ignored); the reply message is "" when nothing is open
	NoteDonePath = "/v1/note-done" // POST NoteDoneCommand
)

// NoteAddCommand is the body of a POST to NoteAddPath. From is the window that
// leaves the note (FOREMAN_CALLER).
type NoteAddCommand struct {
	From string `json:"from"`
	Text string `json:"text"`
	// Ask is the id of an open ask the note is about (--ask, D-516); "" for none.
	Ask string `json:"ask,omitempty"`
}

// NoteDoneCommand is the body of a POST to NoteDonePath.
type NoteDoneCommand struct {
	ID int64 `json:"id"`
}

// NoteHooks is what foremand offers the note commands; a nil Source.Notes
// answers 501.
type NoteHooks struct {
	Add  func(ctx context.Context, from, text, askID string) (string, error)
	List func(ctx context.Context) (string, error)
	Done func(ctx context.Context, id int64) (string, error)
}

func (s Source) mountNotes(mux *http.ServeMux) {
	h := s.Notes
	jsonPost(mux, NoteAddPath, h != nil, func(ctx context.Context, c NoteAddCommand) (string, error) {
		return h.Add(ctx, c.From, c.Text, c.Ask)
	})
	jsonPost(mux, NoteListPath, h != nil, func(ctx context.Context, _ Command) (string, error) { return h.List(ctx) })
	jsonPost(mux, NoteDonePath, h != nil, func(ctx context.Context, c NoteDoneCommand) (string, error) {
		return h.Done(ctx, c.ID)
	})
}
