package model

import "strings"

// AcceptanceNotePrefix starts the note of a passed check run (D-363): the check
// stage writes it, the verdict reads it back as the proof of the items it ran.
const AcceptanceNotePrefix = "acceptance executed: "

// AcceptancePassNote is the note entry of an executed item that passed.
func AcceptancePassNote(id string) string { return id + " pass (exit 0)" }

// AcceptancePassed reports whether a check run's note records item id as executed and passed.
func AcceptancePassed(note, id string) bool {
	rest, ok := strings.CutPrefix(note, AcceptanceNotePrefix)
	if !ok {
		return false
	}
	for _, e := range strings.Split(rest, "; ") {
		if e == AcceptancePassNote(id) {
			return true
		}
	}
	return false
}
