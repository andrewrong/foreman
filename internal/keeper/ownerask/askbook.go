package ownerask

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/andrewrong/foreman/internal/notify/ask"
)

// AskBook is foremand's record of the keeper's asks under <home>/keeper/asks.
// They are not requirement asks (no state-machine row): one file each, so an
// answer survives a restart of either process.
type AskBook struct{ Dir string }

// AskBookDir is where foremand keeps the book of home.
func AskBookDir(home string) string { return filepath.Join(home, "keeper", "asks") }

type bookEntry struct {
	Ask    ask.Ask `json:"ask"`
	Sent   bool    `json:"sent"`
	Answer string  `json:"answer,omitempty"`
}

func (b AskBook) path(id string) (string, error) {
	if id == "" || strings.ContainsAny(id, `/\|`) || strings.HasPrefix(id, ".") {
		return "", fmt.Errorf("ask id %q is not valid", id)
	}
	return filepath.Join(b.Dir, id+".json"), nil
}

func (b AskBook) load(id string) (bookEntry, error) {
	var e bookEntry
	p, err := b.path(id)
	if err != nil {
		return e, err
	}
	raw, err := os.ReadFile(p)
	if errors.Is(err, os.ErrNotExist) {
		return e, ask.ErrUnknownAsk
	}
	if err == nil {
		err = json.Unmarshal(raw, &e)
	}
	return e, err
}

func (b AskBook) save(e bookEntry) error {
	p, err := b.path(e.Ask.ID)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(b.Dir, 0o700); err != nil {
		return err
	}
	raw, _ := json.Marshal(e)
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, p)
}

// Open records a (once per id) and reports whether it still has to be sent to
// the owner.
func (b AskBook) Open(a ask.Ask) (needSend bool, err error) {
	if err := a.Validate(); err != nil {
		return false, err
	}
	e, err := b.load(a.ID)
	if errors.Is(err, ask.ErrUnknownAsk) {
		return true, b.save(bookEntry{Ask: a})
	}
	return err == nil && !e.Sent, err
}

// MarkSent records that the owner got the message.
func (b AskBook) MarkSent(id string) error {
	e, err := b.load(id)
	if err != nil {
		return err
	}
	e.Sent = true
	return b.save(e)
}

// Answer is the chosen option of ask id, "" while it is open.
func (b AskBook) Answer(id string) (string, error) {
	e, err := b.load(id)
	return e.Answer, err
}

// Tap applies the owner's button press: it is ask.Answerer's Fallback for ids
// the work store does not know. A tap on an answered ask is stale, not an error.
func (b AskBook) Tap(_ context.Context, id, option string) (ask.Result, error) {
	e, err := b.load(id)
	if err != nil {
		return ask.Result{}, err
	}
	row := ask.Row{Ask: e.Ask, Status: "open", Answer: e.Answer}
	if e.Answer != "" {
		row.Status = "answered"
		return ask.Result{Ask: row, Stale: true}, nil
	}
	if !slices.ContainsFunc(e.Ask.Options, func(o ask.Option) bool { return o.ID == option }) {
		return ask.Result{}, fmt.Errorf("ask %s: %q is not one of its options", id, option)
	}
	e.Answer = option
	if err := b.save(e); err != nil {
		return ask.Result{}, err
	}
	return ask.Result{Ask: row, Option: option}, nil
}
