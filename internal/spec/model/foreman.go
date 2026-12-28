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
