package context

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/harness/api"
)

func authorInput() Input {
	in := sample()
	in.Role = "author"
	in.RunID = "R-x-1/a1"
	return in
}

// test:author-result-doc-has-test-plan (D-274): the author's context.md
// describes test_plan with the field name `item` and the test fields, and the
// other roles do not get the field.
func TestAuthorResultDocHasTestPlan(t *testing.T) {
	out := Render(authorInput())
	for _, want := range []string{"`test_plan`", "`item`", "`tests`", "`name`", "`file`", "`asserts`", "\"test_plan\""} {
		if !strings.Contains(out, want) {
			t.Errorf("author context lacks %s:\n%s", want, out)
		}
	}
	for _, role := range []string{"coder", "reviewer"} {
		in := authorInput()
		in.Role = role
		if strings.Contains(Render(in), "`test_plan`") {
			t.Errorf("%s context describes the author-only field test_plan", role)
		}
	}
}

// test:author-result-example-passes-validator (D-274): the example shown to the
// author is accepted by the real result validator, so the document cannot drift
// from the check.
func TestAuthorResultExamplePassesValidator(t *testing.T) {
	ex, ok := resultExamples["author"]
	if !ok {
		t.Fatal("no author result example")
	}
	raw := strings.ReplaceAll(ex, resultRunIDPlaceholder, "R-x-1/a1")
	var r struct {
		TestPlan []struct {
			Item string `json:"item"`
		} `json:"test_plan"`
	}
	if err := json.Unmarshal([]byte(raw), &r); err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, it := range r.TestPlan {
		ids = append(ids, it.Item)
	}
	if len(ids) == 0 {
		t.Fatal("example has no test_plan entries")
	}
	if _, err := api.ValidateResult([]byte(raw), api.ResultContext{RunID: "R-x-1/a1", Role: api.RoleAuthor, AcceptanceIDs: ids}); err != nil {
		t.Fatalf("author example rejected by the validator: %v\n%s", err, raw)
	}
}
