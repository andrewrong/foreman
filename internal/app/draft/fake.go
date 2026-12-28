package draft

import (
	"errors"
	"fmt"
	"strings"

	"github.com/andrewrong/foreman/internal/spec/model"
	"github.com/andrewrong/foreman/internal/spec/validate"
)

const fakeCode = "E-SPEC.input.fake"

const fakeFix = "generate the sample with `foreman draft fake`, do not hand-edit it until it passes"

// Judge tells whether a sample is faked (D-666): nil, or why not. An error
// names field paths or line numbers, never a value. JSON takes a JSON document
// or JSONL and leaves the fields named by keep alone; Text takes other text.
type Judge struct {
	JSON func(data []byte, keep []string) error
	Text func(data []byte) error
}

// HomeJudge is the judge of a project of home. No judge is built in yet, so it
// refuses every sample: an unjudged sample never passes (D-666).
func HomeJudge(home, project string) Judge {
	missing := errors.New("this build has no fake-data judge, so no sample can be accepted")
	return Judge{
		JSON: func([]byte, []string) error { return missing },
		Text: func([]byte) error { return missing },
	}
}

// SampleCheck is validate.LocalEnv.SampleCheck over j: JSON and JSONL go to
// the JSON judge whatever the kind, other text to the text judge, and database
// output as plain text is refused (D-666).
func SampleCheck(j Judge) func(field string, in model.Input) []string {
	return func(field string, in model.Input) []string {
		var err error
		switch {
		case validate.SampleFormat(in.Sample) != "txt":
			err = j.JSON([]byte(in.Sample), in.Keep)
		case strings.EqualFold(in.Kind, "db"):
			err = errors.New("database output as plain text cannot be judged: select one JSON object per row (select row_to_json(t) from (...) t)")
		default:
			err = j.Text([]byte(in.Sample))
		}
		if err == nil {
			return nil
		}
		return []string{fmt.Sprintf("%s: %s: %v; %s", field, fakeCode, err, fakeFix)}
	}
}
