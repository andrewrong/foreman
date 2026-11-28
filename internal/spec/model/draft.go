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
	OpenQuestions []string    `json:"open_questions"`
	Ready         bool        `json:"ready"`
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
