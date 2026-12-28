package draft

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/andrewrong/foreman/internal/spec/model"
	"github.com/andrewrong/foreman/internal/spec/validate"
	"github.com/andrewrong/privguard"
	"github.com/andrewrong/privguard/fake"
)

const fakeCode = "E-SPEC.input.fake"

const fakeFix = "generate the sample with `foreman draft fake`, do not hand-edit it until it passes"

// Judge tells whether a JSON or JSONL sample is faked, the fields named by
// keep left as they are (D-666): nil, or why not. A *fake.Refusal names places
// and never a value; any other error is not repeated to anyone.
type Judge func(data []byte, keep []string) error

// HomeJudge is privguard's judge over the global and the project's
// sensitive-terms lists of home, read anew for every sample. It proves how the
// values are written, not where they are from.
func HomeJudge(home, project string) Judge {
	return func(data []byte, keep []string) error {
		terms, err := loadTerms(home, project)
		if err != nil {
			return err
		}
		scanner, err := privguard.New(privguard.Config{Literals: terms})
		if err != nil {
			return err
		}
		return fake.Check(data, fake.Options{Keep: keep, JSONL: validate.SampleFormat(string(data)) == "jsonl", Scanner: scanner})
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
	if validate.SampleFormat(in.Sample) == "txt" {
		if strings.EqualFold(in.Kind, "db") {
			return "database output as plain text cannot be judged: select one JSON object per row (select row_to_json(t) from (...) t) and pipe it into `foreman draft fake --jsonl`"
		}
		return "a sample that is not JSON or JSONL cannot be faked yet: leave sample out, give sample_unavailable with the reason, and describe the format in assumptions with invented values"
	}
	if why := keepProblem(data, in.Keep); why != "" {
		return why
	}
	err := j(data, in.Keep)
	var refusal *fake.Refusal
	switch {
	case err == nil:
		return ""
	case errors.As(err, &refusal):
		return "the sample is not proven fake at " + strings.Join(refusal.Problems, ", ") + "; " + fakeFix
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
