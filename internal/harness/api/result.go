package api

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"unicode/utf8"

	"github.com/andrewrong/foreman/internal/spec/model"
)

// Result file schema versions foremand accepts (protocol-run compat: the
// current and the previous one; today only 1 exists).
const (
	ResultSchemaVersion    = 1
	minResultSchemaVersion = 1
)

// Result mirrors PF-RESULT. Finding and Discovery are defined here because
// internal/spec/model has no Finding/Discovery types yet (entities E-FIND,
// E-DISC are stored in work.db); the shapes below are the session-written
// subset.
type Result struct {
	SchemaVersion int              `json:"schema_version"`
	RunID         string           `json:"run_id"`
	Role          Role             `json:"role"`
	Status        string           `json:"status"`
	Commits       []string         `json:"commits,omitempty"`
	Acceptance    []AcceptanceItem `json:"acceptance,omitempty"`
	Findings      *[]Finding       `json:"findings,omitempty"`
	Verdict       string           `json:"verdict,omitempty"`
	ClosedFinds   []string         `json:"closed_findings,omitempty"`
	PRBodyExtra   string           `json:"pr_body_extra,omitempty"` // D-100 ③: reviewer only
	// Truncated lists the free-text fields cut to their limit (D-107); set
	// by ValidateResult, never read from the file.
	Truncated []string `json:"-"`
	// Dropped lists the auxiliary entries (discoveries) left out because they
	// were malformed (D-152); set by ValidateResult, never read from the file.
	Dropped     []string        `json:"-"`
	Discoveries []Discovery     `json:"discoveries,omitempty"`
	Decision    string          `json:"decision,omitempty"`
	Guidance    string          `json:"guidance,omitempty"`
	Access      *AccessRequest  `json:"access,omitempty"`
	Ask         *model.OwnerAsk `json:"ask,omitempty"`
	// ForemanDefect is D-138 2: the cause lies in something foreman controls.
	ForemanDefect *model.ForemanDefect `json:"foreman_defect,omitempty"`
	Note          string               `json:"note,omitempty"`
	// L0Waiver is the coder's reason for submitting without a passing L0 script
	// run: an environmental or unrelated failure (D-222).
	L0Waiver string `json:"l0_waiver,omitempty"`
	// TestPlan is the author's item-to-tests mapping (D-245).
	TestPlan []TestPlanItem `json:"test_plan,omitempty"`
}

// AcceptanceItem is one coder acceptance self-report.
type AcceptanceItem struct {
	ID       string `json:"id"`
	Result   string `json:"result"`
	Evidence string `json:"evidence"`
}

// Location is Finding.location.
type Location struct {
	Path string `json:"path"`
	Line int    `json:"line"`
}

// Finding is a reviewer finding as written by the session: no id, status or
// round; kind is fixed to review (PF-RESULT).
type Finding struct {
	Scope     string    `json:"scope"`
	Severity  string    `json:"severity"`
	Location  *Location `json:"location"`
	Problem   string    `json:"problem"`
	CloseWhen string    `json:"close_when"`

	// Fields a session must not set; present only to detect them.
	ID     *string `json:"id,omitempty"`
	Kind   *string `json:"kind,omitempty"`
	Status *string `json:"status,omitempty"`
	Round  *int    `json:"round,omitempty"`
}

// Evidence is {path, line} or {cmd, output_line}.
type Evidence struct {
	Path       string `json:"path,omitempty"`
	Line       int    `json:"line,omitempty"`
	Cmd        string `json:"cmd,omitempty"`
	OutputLine string `json:"output_line,omitempty"`
}

// Discovery is E-DISC as written by the session.
type Discovery struct {
	Kind       string    `json:"kind"`
	Ref        string    `json:"ref,omitempty"`
	Text       string    `json:"text"`
	Evidence   *Evidence `json:"evidence,omitempty"`
	Supersedes string    `json:"supersedes,omitempty"`
}

// AccessRequest is result.access.
type AccessRequest struct {
	Resource string `json:"resource"`
	Reason   string `json:"reason"`
}

// ResultContext is what foremand knows about the run being validated.
type ResultContext struct {
	RunID string
	Role  Role
	// Scope is "step" or "requirement"; it selects the rescuer decision enum.
	Scope string
	// AcceptanceIDs are the current step's acceptance ids; a coder ok result
	// must cover all of them (empty = no coverage check).
	AcceptanceIDs []string
}

// ValidationError lists every violation found (bad_result, PP-4).
type ValidationError struct{ Problems []string }

func (e *ValidationError) Error() string {
	return "result.json invalid: " + strings.Join(e.Problems, "; ")
}

func discKinds() []string {
	return []string{"answer", "extra_file", "spec_conflict", "cause_proof", "access_request", "note"}
}

func reqDecisions() []string {
	return []string{"retry", "replan", "drop_requirement", "ask_owner", "foreman_defect"}
}

func stepDecisions() []string {
	return []string{"retry", "drop_step", "replan", "ask_owner", "foreman_defect"}
}

func in(v string, set []string) bool {
	for _, s := range set {
		if s == v {
			return true
		}
	}
	return false
}

// ValidateResult decodes and validates result.json against PF-RESULT. On
// success it returns the Result; otherwise a *ValidationError (or a plain
// error for undecodable JSON).
func ValidateResult(raw []byte, ctx ResultContext) (*Result, error) {
	raw = evidenceAsText(raw)
	raw, rawDiscs := splitDiscoveries(raw)
	dec := json.NewDecoder(bytes.NewReader(raw))
	var r Result
	if err := dec.Decode(&r); err != nil {
		return nil, fmt.Errorf("result.json invalid: %w", err)
	}
	if dec.More() {
		return nil, errors.New("result.json invalid: trailing data")
	}
	var p []string
	bad := func(f string, a ...any) { p = append(p, fmt.Sprintf(f, a...)) }

	switch {
	case r.SchemaVersion > ResultSchemaVersion:
		bad("schema_version %d is newer than supported %d", r.SchemaVersion, ResultSchemaVersion)
	case r.SchemaVersion < minResultSchemaVersion:
		bad("schema_version %d is not supported", r.SchemaVersion)
	}
	if r.RunID != ctx.RunID {
		bad("run_id %q does not match run %q", r.RunID, ctx.RunID)
	}
	if r.Role != ctx.Role {
		bad("role %q does not match run role %q", r.Role, ctx.Role)
	}
	switch r.Status {
	case "ok", "spec_conflict", "access_request":
	case "env_blocked": // the coder's own words for an environment failure (D-223 2)
		if ctx.Role != RoleCoder {
			bad("status env_blocked is for the coder only")
		}
	case "objection": // the coder cannot satisfy the author's tests (D-249)
		if ctx.Role != RoleCoder {
			bad("status objection is for the coder only")
		}
	default:
		bad("status %q must be ok, spec_conflict, access_request, env_blocked or objection", r.Status)
	}
	clip(&r.Note, 500, "note", &r.Truncated)
	clip(&r.L0Waiver, 500, "l0_waiver", &r.Truncated)
	if r.PRBodyExtra != "" {
		validatePRBodyExtra(&r, ctx, bad)
	}
	ok := r.Status == "ok"

	if r.Status == "access_request" && (r.Access == nil || r.Access.Resource == "" || r.Access.Reason == "") {
		bad("access {resource, reason} required when status == access_request")
	}
	if r.Status == "env_blocked" && strings.TrimSpace(r.Note) == "" {
		bad("note (the failing command and an error summary) required when status == env_blocked")
	}
	if r.Status == "objection" && strings.TrimSpace(r.Note) == "" {
		bad("note (which test cannot be satisfied and why) required when status == objection")
	}
	if r.ForemanDefect != nil {
		validateForemanDefect(&r, ctx, bad)
	}
	// A foreman defect stops the Run before it has anything to hand over: the
	// role's usual required fields are waived.
	if ok && ctx.Role == RoleCoder && r.ForemanDefect == nil {
		validateCoder(&r, ctx, bad)
	}
	if ok && ctx.Role == RoleAuthor && r.ForemanDefect == nil {
		validateAuthor(&r, ctx, bad)
	}
	if ok && ctx.Role == RoleReviewer && r.ForemanDefect == nil {
		validateReviewer(&r, ctx, bad)
	}
	if ok && ctx.Role == RoleRescuer {
		validateRescuer(&r, ctx, bad)
	}
	if len(p) > 0 {
		return nil, &ValidationError{Problems: p}
	}
	keepDiscoveries(&r, rawDiscs)
	return &r, nil
}

// validateCommits requires at least one commit and that every id is a full
// 40-character hex sha; role names the result kind in the message.
func validateCommits(r *Result, role string, bad func(string, ...any)) {
	if len(r.Commits) < 1 {
		bad("commits: at least 1 required for %s ok", role)
	}
	for _, c := range r.Commits {
		if !fullSHA(c) {
			bad("commits: %q is not a full 40-character lowercase hex commit id (no abbreviations)", c)
		}
	}
}

func validateCoder(r *Result, ctx ResultContext, bad func(string, ...any)) {
	validateCommits(r, "coder", bad)
	seen := map[string]bool{}
	for _, a := range r.Acceptance {
		if a.ID == "" {
			bad("acceptance item without id")
		}
		if !in(a.Result, []string{"pass", "fail", "cannot_check"}) {
			bad("acceptance %s: result %q must be pass, fail or cannot_check", a.ID, a.Result)
		}
		seen[a.ID] = true
	}
	if len(r.Acceptance) == 0 && len(ctx.AcceptanceIDs) == 0 {
		bad("acceptance required for coder ok")
	}
	for _, id := range ctx.AcceptanceIDs {
		if !seen[id] {
			bad("acceptance %s not covered", id)
		}
	}
}

func validateReviewer(r *Result, _ ResultContext, bad func(string, ...any)) {
	if r.Findings == nil {
		bad("findings required for reviewer ok")
	}
	if r.Verdict != "approve" && r.Verdict != "changes" {
		bad("verdict %q must be approve or changes", r.Verdict)
	}
	if r.Findings == nil {
		return
	}
	blocking := false
	for i, f := range *r.Findings {
		if f.ID != nil || f.Status != nil || f.Round != nil {
			bad("finding %d: id, status and round are set by foremand", i)
		}
		if f.Kind != nil && *f.Kind != "review" {
			bad("finding %d: kind must be review", i)
		}
		if f.Scope == "" || f.Problem == "" || f.CloseWhen == "" {
			bad("finding %d: scope, problem and close_when are required", i)
		}
		clip(&(*r.Findings)[i].Problem, 300, fmt.Sprintf("finding %d problem", i), &r.Truncated)
		clip(&(*r.Findings)[i].CloseWhen, 200, fmt.Sprintf("finding %d close_when", i), &r.Truncated)
		switch f.Severity {
		case "blocking":
			blocking = true
		case "minor":
		case "info", "nit", "suggestion", "low", "trivial", "note", "optional":
			// D-109: a non-blocking word other than "minor" is read as minor.
			(*r.Findings)[i].Severity = "minor"
			r.Truncated = append(r.Truncated, fmt.Sprintf("finding %d severity %s→minor", i, f.Severity))
		default:
			bad("finding %d: severity %q must be blocking or minor", i, f.Severity)
		}
		if f.Location == nil || f.Location.Path == "" {
			bad("finding %d: location.path required", i)
		}
	}
	if blocking && r.Verdict == "approve" {
		bad("blocking finding present but verdict is approve")
	}
}

// MaxPRBodyExtra is the longest pr_body_extra (PF-RESULT).
const MaxPRBodyExtra = 2000

func validatePRBodyExtra(r *Result, ctx ResultContext, bad func(string, ...any)) {
	if ctx.Role != RoleReviewer {
		bad("pr_body_extra may only be written by a reviewer")
	}
	if utf8.RuneCountInString(r.PRBodyExtra) > MaxPRBodyExtra {
		bad("pr_body_extra longer than %d", MaxPRBodyExtra)
	}
	for _, c := range r.PRBodyExtra {
		if c != '\n' && (c < ' ' || c == 0x7f) {
			bad("pr_body_extra must be plain text: control character %q", c)
			return
		}
	}
}

func validateRescuer(r *Result, ctx ResultContext, bad func(string, ...any)) {
	set := stepDecisions()
	if ctx.Scope == "requirement" {
		set = reqDecisions()
	}
	if !in(r.Decision, set) {
		bad("decision %q not in %v for %s scope", r.Decision, set, ctx.Scope)
	}
	if r.Decision == "drop_requirement" {
		bad("decision drop_requirement is not allowed: dropping a requirement is an owner decision (category E); use ask_owner with ask.category E (D-134 2)")
	}
	if r.Decision == "ask_owner" {
		validateAsk(r.Ask, ctx.Scope, bad)
	}
	if r.Decision == "foreman_defect" && r.ForemanDefect == nil {
		bad("foreman_defect {reason, evidence} required when decision == foreman_defect")
	}
	if r.ForemanDefect != nil && r.Decision != "foreman_defect" {
		bad("a rescuer reports a foreman defect with decision foreman_defect, not %q", r.Decision)
	}
	if r.Decision == "retry" && r.Guidance == "" {
		bad("guidance required when decision == retry")
	}
	if utf8.RuneCountInString(r.Guidance) > 1000 {
		bad("guidance longer than 1000")
	}
}

// Limits of the foreman_defect text (PF-RESULT); a longer text is cut (D-107).
const (
	maxDefectReason     = 300
	maxDefectEvidence   = 500
	maxDefectWorkaround = 300
)

func validateForemanDefect(r *Result, ctx ResultContext, bad func(string, ...any)) {
	if !in(string(ctx.Role), []string{string(RoleCoder), string(RoleReviewer), string(RoleRescuer)}) {
		bad("foreman_defect may only be reported by a coder, reviewer or rescuer")
		return
	}
	d := r.ForemanDefect
	if strings.TrimSpace(d.Reason) == "" || strings.TrimSpace(d.Evidence) == "" {
		bad("foreman_defect.reason and foreman_defect.evidence are required")
	}
	clip(&d.Reason, maxDefectReason, "foreman_defect.reason", &r.Truncated)
	clip(&d.Evidence, maxDefectEvidence, "foreman_defect.evidence", &r.Truncated)
	clip(&d.Workaround, maxDefectWorkaround, "foreman_defect.workaround", &r.Truncated)
}

// splitDiscoveries takes the discoveries array out of the raw result so that
// a malformed entry (wrong JSON types included) cannot fail the decoding of
// the whole file (D-152): discoveries are auxiliary, the core fields are not.
func splitDiscoveries(raw []byte) ([]byte, []json.RawMessage) {
	var top map[string]json.RawMessage
	if json.Unmarshal(raw, &top) != nil {
		return raw, nil
	}
	field, ok := top["discoveries"]
	if !ok {
		return raw, nil
	}
	delete(top, "discoveries")
	out, err := json.Marshal(top)
	if err != nil {
		return raw, nil
	}
	var entries []json.RawMessage
	if json.Unmarshal(field, &entries) != nil {
		return out, []json.RawMessage{field} // not a list: one malformed entry
	}
	return out, entries
}

// keepDiscoveries decodes and checks each discovery; a malformed one is
// dropped and recorded in r.Dropped, never an error (D-152).
func keepDiscoveries(r *Result, entries []json.RawMessage) {
	for i, e := range entries {
		var d Discovery
		if err := json.Unmarshal(e, &d); err != nil {
			r.Dropped = append(r.Dropped, fmt.Sprintf("discovery %d: unreadable (%v)", i, err))
			continue
		}
		if why := discoveryProblem(d); why != "" {
			r.Dropped = append(r.Dropped, fmt.Sprintf("discovery %d: %s", i, why))
			continue
		}
		r.Discoveries = append(r.Discoveries, d)
	}
}

func discoveryProblem(d Discovery) string {
	if !in(d.Kind, discKinds()) {
		return fmt.Sprintf("kind %q unknown", d.Kind)
	}
	if d.Text == "" || utf8.RuneCountInString(d.Text) > 500 {
		return "text required, max 500"
	}
	if in(d.Kind, []string{"answer", "spec_conflict", "extra_file"}) {
		e := d.Evidence
		if e == nil || !((e.Path != "" && e.Line > 0) || (e.Cmd != "" && e.OutputLine != "")) {
			return fmt.Sprintf("evidence {path,line} or {cmd,output_line} required for kind %s", d.Kind)
		}
	}
	return ""
}

// fullSHA reports whether s is a full 40-character lowercase hex object id.
func fullSHA(s string) bool {
	if len(s) != 40 {
		return false
	}
	for _, c := range s {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// clip cuts a free-text field to max characters, ending it with "…", and
// records the cut (D-107): an overlong description is accepted shortened
// rather than costing the whole Run as bad_result. Fields whose exact text
// matters (pr_body_extra, guidance) keep their hard limit.
func clip(s *string, max int, name string, cut *[]string) {
	n := utf8.RuneCountInString(*s)
	if n <= max {
		return
	}
	r := []rune(*s)
	*s = string(r[:max-1]) + "…"
	*cut = append(*cut, fmt.Sprintf("%s %d→%d", name, n, max))
}

// evidenceAsText accepts foreman_defect.evidence written as a list of lines
// (sessions do that, R-optdesk-18 2026-11-30) by joining it into the one text
// PF-RESULT specifies. Anything else is left for the decoder to judge.
func evidenceAsText(raw []byte) []byte {
	var top map[string]json.RawMessage
	if json.Unmarshal(raw, &top) != nil {
		return raw
	}
	var d map[string]json.RawMessage
	if json.Unmarshal(top["foreman_defect"], &d) != nil {
		return raw
	}
	var lines []string
	if json.Unmarshal(d["evidence"], &lines) != nil {
		return raw
	}
	d["evidence"], _ = json.Marshal(strings.Join(lines, "\n"))
	top["foreman_defect"], _ = json.Marshal(d)
	out, err := json.Marshal(top)
	if err != nil {
		return raw
	}
	return out
}

// CheckResultFile validates the result.json at path as a session would see it
// judged (D-152). It returns the problems (empty when the file is accepted)
// and the warnings of an accepted file (entries dropped or cut).
func CheckResultFile(path string, ctx ResultContext) (problems, warnings []string) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return []string{"result.json is missing: write it to " + path + " as context.md describes"}, nil
	}
	res, err := ValidateResult(raw, ctx)
	if err != nil {
		var ve *ValidationError
		if errors.As(err, &ve) {
			return ve.Problems, nil
		}
		return []string{err.Error()}, nil
	}
	for _, d := range res.Dropped {
		warnings = append(warnings, "will be dropped: "+d)
	}
	for _, t := range res.Truncated {
		warnings = append(warnings, "cut to the limit by the program, not an error and nothing to rewrite: "+t)
	}
	return nil, warnings
}
