package model

// Draft is a draft.json of an intake Run (spec/design/protocol-intake.yaml
// file). The json tags are the file's field names. role/intake validates it
// and hands it to the scheduler in Event.Intake; the inbox (D-092) reads the
// same file format, so both go through validate.Draft.
type Draft struct {
	SchemaVersion int         `json:"schema_version"`
	ReqID         string      `json:"req_id"`
	Spec          Spec        `json:"spec"`
	Size          Size        `json:"size"`
	SingleStep    *SingleStep `json:"single_step"`
	// After lists the requirements that must be merged before this one starts
	// planning or building (D-188); optional.
	After []After `json:"after,omitempty"`
	// Priority is P0..P3; empty means P2 (D-187).
	Priority      string   `json:"priority,omitempty"`
	OpenQuestions []string `json:"open_questions"`
	// Kind, Layers and EstLines are the drafter's own declarations the
	// split criteria b-f are checked against mechanically (D-223 9): Kind is
	// one of behavior, refactor, migration; Layers names the layers touched
	// (data model, computation, API, page); EstLines is the estimated
	// non-test lines.
	Kind     string   `json:"kind"`
	Layers   []string `json:"layers"`
	EstLines int      `json:"est_lines"`
	Ready    bool     `json:"ready"`
	// Inputs are real samples of the external data the change consumes and
	// Assumptions what the window did not verify (D-522); both optional and
	// stored in the requirement's spec.
	Inputs      []Input  `json:"inputs,omitempty"`
	Assumptions []string `json:"assumptions,omitempty"`
	// Design lists the design source and screenshots a frontend change must
	// match (D-524); paths are relative to the draft file.
	Design []Design `json:"design,omitempty"`
}

// After is one prerequisite edge (D-188): the requirement Req must reach Until
// before the owner of the edge starts. Until is "merged" (the default); the
// value "deployed" is reserved for phase 3 and rejected.
type After struct {
	Req   string `yaml:"req" json:"req"`
	Until string `yaml:"until,omitempty" json:"until,omitempty"`
}

// UntilMerged is the only supported After.Until (D-188).
const UntilMerged = "merged"

// AfterIDs lists the prerequisite requirement ids of a.
func AfterIDs(a []After) []string {
	out := make([]string, 0, len(a))
	for _, e := range a {
		out = append(out, e.Req)
	}
	return out
}

// AfterOf builds merged-until edges from ids.
func AfterOf(ids []string) []After {
	out := make([]After, 0, len(ids))
	for _, id := range ids {
		out = append(out, After{Req: id, Until: UntilMerged})
	}
	return out
}

// SingleStep is the fast lane step of a size s draft (D-046).
type SingleStep struct {
	Goal       string   `json:"goal"`
	Acceptance []string `json:"acceptance"`
	Touches    []string `json:"touches"`
}

// IntakeOut is what an intake Run left: the draft it wrote (nil when
// draft.json was missing or unreadable), the raw bytes of the accepted file,
// the reply for the owner and the reasons the next turn must see.
type IntakeOut struct {
	Draft *Draft
	Raw   []byte
	Reply string
	// Problems are why draft.json was refused, or why a draft that claims
	// ready=true is not (E-SPEC, single_step); they go into the next turn.
	Problems []string
	// Submittable is true when ready=true and every check passed: the reply
	// then carries the [提交] and [继续修改] buttons.
	Submittable bool
}

// IntakeInput is what an intake session is told (protocol-intake PI-1): the
// draft and the conversation come from the database, never from a transcript.
type IntakeInput struct {
	RunID        string
	Constitution string
	Project      string
	ReqID        string
	Draft        string   // the last accepted draft.json, empty before the first turn
	Problems     []string // why the previous turn's draft.json was refused
	Turns        []IntakeTurn
}

// Speakers of intake_turns.
const (
	SpeakerOwner  = "owner"
	SpeakerIntake = "intake"
)

// IntakeTurn is one row of intake_turns.
type IntakeTurn struct {
	Seq     int
	Speaker string // owner|intake
	Text    string
	New     bool // an owner turn this Run has to answer
}
