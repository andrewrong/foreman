package validate

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/spec/model"
)

// The submit skill (skills/foreman-submit) ships example drafts that agents copy.
// They must pass the validator the inbox runs, or the skill teaches rejections.
func TestSubmitSkillExamplesValid(t *testing.T) {
	dir := filepath.Join("..", "..", "..", "skills", "foreman-submit")
	for _, name := range []string{"example-draft.json", "example-single-step.json", "example-with-inputs.json", "example-with-design.json"} {
		raw, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		d, err := DecodeDraft(raw)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if problems, _, _ := Draft(d); len(problems) != 0 {
			t.Errorf("%s is rejected by the inbox validator: %v", name, problems)
		}
		long := d
		long.Spec.Goal = strings.Repeat("g", 501)
		problems, _, _ := Draft(long)
		if !strings.Contains(strings.Join(problems, "\n"), "E-SPEC.goal.max_len") {
			t.Errorf("%s with a 501-character goal must be rejected on goal length, got %v", name, problems)
		}
	}
	raw, err := os.ReadFile(filepath.Join(dir, "example-single-step.json"))
	if err != nil {
		t.Fatal(err)
	}
	if d, _ := DecodeDraft(raw); d.Size != model.SizeS || d.SingleStep == nil {
		t.Errorf("example-single-step.json must be a size s draft with single_step, got size %q", d.Size)
	}
}
