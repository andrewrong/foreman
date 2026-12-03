// Package decide holds the pure helpers the state package re-exports: the
// text of an owner ask (AskContent), failure signatures and log cutting, and
// the Config the writers of package state take. The step state machine itself
// is the blueprint machine of state/blueprint; the legacy step and hold tables
// are gone (D-263).
package decide

import "github.com/andrewrong/foreman/internal/spec/model"

// AskContent is the text of an OwnerAsk.
type AskContent struct {
	HItem       string // H1..H7; used when the effect names none
	Category    string // A..F (D-134); empty: the fixed category of the H item
	Title       string // structured asks only (D-134)
	Situation   string
	Facts       []AskFact
	Inferred    []string
	What        string
	Changes     string
	Checked     string
	Options     []AskOption // 2..3
	Recommended string      // option id
}

// AskOption is one choice of an OwnerAsk.
type AskOption = model.AskOption

// AskFact is a sourced statement of a structured ask (D-134).
type AskFact = model.AskFact
