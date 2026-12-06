package model

// The red-green proof is advisory (D-300): the check stage writes its verdict into
// the note of a passing check Run, and the scheduler reads those lines back for
// the reviewer's context. Both sides share these texts.
const (
	// RedGreenWarning starts each note line that is a finding of the proof.
	RedGreenWarning = "red-green not proven: "
	// NoRedKey is the commit trailer in which the coder says why a test could not be seen red.
	NoRedKey = "No-Red"
	// NoRedLine starts the note line that carries such a reason.
	NoRedLine = "No-Red (the coder's reason why red was not possible): "
)
