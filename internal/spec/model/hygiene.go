package model

// Hygiene is the sandbox test hygiene verdict of one L0 run (D-323 S2): the
// failing tests that the sandbox, not the code, explains, each with a class
// and a fixed fix hint.
type Hygiene struct {
	// Known is false when there is no L0 output to judge (no health record).
	Known bool
	// OK is true for a passing run.
	OK bool
	// Env is true when the run failed with an environment-class failure; the
	// health check has then already told the main window (D-384).
	Env   bool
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

// AdmissionFinding is one admission standard item that is not met (D-323): the
// S id, why, the fixed fix hint, the path a fix would touch and who can fix it.
// Owner findings (config, credentials, repository settings, the choice of a
// package manager, the deployment declaration) never go into a requirement.
type AdmissionFinding struct {
	Std    string
	Reason string
	Hint   string
	Touch  string
	Owner  bool
}
