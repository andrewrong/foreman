package draft

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"

	"github.com/andrewrong/foreman/internal/spec/model"
	"github.com/andrewrong/foreman/internal/spec/validate"
	"github.com/andrewrong/foreman/internal/workspace/leaks"
	"github.com/andrewrong/privguard"
	"github.com/andrewrong/privguard/fake"
)

const fakeCode = "E-SPEC.input.fake"

const fakeFix = "generate the sample with `foreman draft fake`, do not hand-edit it until it passes"

// textFix is fakeFix for a sample that is a text.
const textFix = "generate the sample with `foreman draft fake --text`, do not hand-edit it until it passes; " + namesWarning

// namesWarning is what no judge can see (D-669).
const namesWarning = "names of people, companies and projects are not replaced or recognised, so a faked sample is not thereby public: check them against the terms lists and by reading it"

// jsonInText is the start of an object or list of strings, or a quoted field
// name, also with the quotes escaped. The text judge does not know a name, so
// JSON that does not parse as a whole must not reach it (D-669).
var jsonInText = regexp.MustCompile(`[{\[]\s*\\*"|"[^"\n]*\\*"\s*:`)

const holdsJSON = "the text holds JSON, whose fields cannot be judged in a text: give the JSON as its own sample (one value, or one on each line) and the rest as text without it"

// Judge tells whether a sample is faked, the fields named by keep left as they
// are (D-666, D-669): nil, or why not. A *fake.Refusal names places
// and never a value; any other error is not repeated to anyone.
type Judge func(data []byte, keep []string) error

// HomeJudge is privguard's judge over the global and the project's
// sensitive-terms lists of home, read anew for every sample. What is neither
// JSON nor JSONL is judged as text. It proves how the
// values are written, not where they are from.
func HomeJudge(home, project string) Judge {
	return func(data []byte, keep []string) error {
		terms, err := loadTerms(home, project)
		if err != nil {
			return err
		}
		scanner, err := leaks.NewScanner(privguard.Config{Literals: terms})
		if err != nil {
			return err
		}
		format := validate.SampleFormat(string(data))
		if format == "txt" {
			return fake.CheckText(data, fake.Options{Keep: keep, Scanner: scanner})
		}
		return fake.Check(data, fake.Options{Keep: keep, JSONL: format == "jsonl", Scanner: scanner})
	}
}

// SampleCheck is validate.LocalEnv.SampleCheck over j (D-666).
func SampleCheck(j Judge) func(field string, in model.Input) []string {
	return func(field string, in model.Input) []string {
		if why := sampleProblem(j, in); why != "" {
			return []string{fmt.Sprintf("%s: %s: %s", field, fakeCode, why)}
		}
		return nil
	}
}

// sampleProblem is why the sample of in is not accepted, or "".
func sampleProblem(j Judge, in model.Input) string {
	data := []byte(in.Sample)
	fix := fakeFix
	if validate.SampleFormat(in.Sample) == "txt" {
		switch {
		case strings.EqualFold(in.Kind, "db"):
			return "database output as plain text cannot be judged: select one JSON object per row (select row_to_json(t) from (...) t) and pipe it into `foreman draft fake --jsonl`"
		case len(in.Keep) > 0:
			return "keep applies to JSON and JSONL samples only"
		case jsonInText.Match(data):
			return holdsJSON
		}
		fix = textFix
	} else if why := keepProblem(data, in.Keep); why != "" {
		return why
	}
	err := j(data, in.Keep)
	var refusal *fake.Refusal
	switch {
	case err == nil:
		return ""
	case errors.As(err, &refusal):
		return "the sample is not proven fake at " + strings.Join(refusal.Problems, ", ") + "; " + fix
	}
	return "the judge could not read the sample (its syntax, or the terms lists of the home); " + fakeFix
}

// keepProblem says which keep entry names no field of data, by its place: the
// name may be a value given by mistake. Input that does not parse is left to
// whoever reads it next.
func keepProblem(data []byte, keep []string) string {
	fields := map[string]bool{}
	var walk func(any)
	walk = func(v any) {
		switch x := v.(type) {
		case []any:
			for _, e := range x {
				walk(e)
			}
		case map[string]any:
			for name, e := range x {
				fields[name] = true
				walk(e)
			}
		}
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	for {
		var v any
		if err := dec.Decode(&v); errors.Is(err, io.EOF) {
			break
		} else if err != nil {
			return ""
		}
		walk(v)
	}
	if i := slices.IndexFunc(keep, func(name string) bool { return !fields[name] }); i >= 0 {
		return fmt.Sprintf("keep entry %d names no field of the sample", i+1)
	}
	return ""
}
