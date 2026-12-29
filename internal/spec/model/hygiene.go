package model

// Hygiene is the sandbox test hygiene verdict of one L0 run (D-323 S2): the
// failing tests that the sandbox, not the code, explains, each with a class
// and a fixed fix hint.
type Hygiene struct {
	// Known is false when there is no L0 output to judge (no health record).
	Known bool
	// OK is true for a passing run.
	OK    bool
	Items []HygieneItem
}

// HygieneItem is one failing test classified by its output.
type HygieneItem struct {
	// Class is H1 (write outside TMPDIR or the sandbox), H2 (network) or H3
	// (fixed port).
	Class string
	Pkg   string
	Test  string
	Hint  string
}

// AdmissionFinding is one admission standard item that is not met and that
// configuration, credentials, repository settings or the choice of a package
// manager solve (D-323): the S id, why and the fixed fix hint.
type AdmissionFinding struct {
	Std    string
	Reason string
	Hint   string
}
