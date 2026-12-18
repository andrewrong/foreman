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
	NoteAskPath  = "/v1/note-ask"  // POST NoteAskCommand: a note the owner answers with a button (D-528)
)

// NoteAddCommand is the body of a POST to NoteAddPath. From is the window that
// leaves the note (FOREMAN_CALLER).
type NoteAddCommand struct {
	From string `json:"from"`
	Text string `json:"text"`
	// Ask is the id of an open ask the note is about (--ask, D-516); "" for none.
	Ask string `json:"ask,omitempty"`
}

// NoteOption is one button of a decision note.
type NoteOption struct {
	ID    string `json:"id"`
	Label string `json:"label"`
}

// NoteAskCommand is the body of a POST to NoteAskPath (D-528): the question the
// main window needs the owner to decide, and the buttons to answer it with.
type NoteAskCommand struct {
	From     string       `json:"from"`
	Question string       `json:"question"`
	Options  []NoteOption `json:"options"`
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
	// Ask files a decision note and sends it to the owner with one button per option (D-528).
	Ask func(ctx context.Context, from, question string, opts []NoteOption) (string, error)
}

func (s Source) mountNotes(mux *http.ServeMux) {
	h := s.Notes
	jsonPost(mux, NoteAddPath, h != nil, func(ctx context.Context, c NoteAddCommand) (string, error) {
		return h.Add(ctx, c.From, c.Text, c.Ask)
	})
	jsonPost(mux, NoteAskPath, h != nil && h.Ask != nil, func(ctx context.Context, c NoteAskCommand) (string, error) {
		return h.Ask(ctx, c.From, c.Question, c.Options)
	})
	jsonPost(mux, NoteListPath, h != nil, func(ctx context.Context, _ Command) (string, error) { return h.List(ctx) })
	jsonPost(mux, NoteDonePath, h != nil, func(ctx context.Context, c NoteDoneCommand) (string, error) {
		return h.Done(ctx, c.ID)
	})
}
