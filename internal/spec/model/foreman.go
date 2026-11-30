package model

// ForemanDefect is what a session reports in result.json foreman_defect
// (D-138 2): the cause lies in something foreman controls (the PR body, content
// foreman generates that CI reads, sandbox or permission configuration), so no
// session can fix it. Workaround is optional: a way round the defect.
type ForemanDefect struct {
	Reason     string `json:"reason"`
	Evidence   string `json:"evidence"`
	Workaround string `json:"workaround,omitempty"`
}

// ForemanHold is E-REQ.foreman_defect: the defect a requirement waits on under
// hold=foreman, kept after the hold is resumed so that a repeat is recognised.
type ForemanHold struct {
	ForemanDefect
	// Signature is the failure signature (D-138 1) of the latest check failure
	// of the requirement when the hold started; without one, the signature of
	// the reason.
	Signature string `json:"signature"`
	// Resumed is true once a new foremand version resumed the hold and no
	// defect has been recorded since.
	Resumed bool `json:"resumed"`
	// Count is how many times the requirement entered hold=foreman.
	Count int `json:"count"`
	// Again marks a hold entered after a resume with the same signature: the
	// last fix did not help.
	Again bool `json:"again,omitempty"`
}
