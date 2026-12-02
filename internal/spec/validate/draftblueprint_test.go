package validate

import (
	"fmt"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/spec/model"
)

// outcomes builds n executable acceptance items (verify=test).
func outcomes(n int) []model.Acceptance {
	out := make([]model.Acceptance, n)
	for i := range out {
		out[i] = model.Acceptance{ID: fmt.Sprintf("A%d", i+1), EARS: "系统应当记录每次转移",
			Verify: model.VerifyTest, VerifyDetail: "go test runs TestLog", SandboxOK: true}
	}
	return out
}

func joined(d model.Draft) string {
	p, _, _ := Draft(d)
	return strings.Join(p, "\n")
}

// D-223 9: more than 800 estimated lines is rejected, 400 to 800 is only
// recorded; the boundaries are exact.
func TestDraftRejectsTooManyEstimatedLines(t *testing.T) {
	for _, tc := range []struct {
		lines  int
		reject bool
	}{{399, false}, {400, false}, {800, false}, {801, true}} {
		d := readyDraft()
		d.EstLines = tc.lines
		problems, req, _ := Draft(d)
		if got := len(problems) > 0; got != tc.reject {
			t.Errorf("est_lines %d: rejected=%v, problems %v", tc.lines, got, problems)
		}
		if tc.reject && !strings.Contains(strings.Join(problems, "\n"), fmt.Sprintf("估计行数 %d > 800", tc.lines)) {
			t.Errorf("est_lines %d: the rejection must carry the number: %v", tc.lines, problems)
		}
		if !tc.reject && (req.Spec.Sizing == nil || req.Spec.Sizing.EstLines != tc.lines) {
			t.Errorf("est_lines %d: an accepted draft records its estimate: %+v", tc.lines, req.Spec.Sizing)
		}
	}
}

// The 400 to 800 band is accepted and flagged in the record, below it is not.
func TestDraftRecordsLargeEstimateButAccepts(t *testing.T) {
	for lines, want := range map[int]bool{399: false, 400: true, 800: true} {
		d := readyDraft()
		d.EstLines = lines
		problems, req, steps := Draft(d)
		if len(problems) != 0 || len(steps) != 1 {
			t.Fatalf("%d lines must be accepted: %v", lines, problems)
		}
		if got := req.Spec.Sizing.Large; got != want {
			t.Errorf("%d lines: Sizing.Large = %v, want %v", lines, got, want)
		}
	}
}

// Every unmet criterion is named with its measured number, not just the first.
func TestDraftRejectionNamesCriteriaAndNumbers(t *testing.T) {
	d := readyDraft()
	d.Size, d.SingleStep = model.SizeM, nil
	d.Spec.Outcome = outcomes(11)
	d.EstLines = 950
	d.Layers = []string{"data", "compute", "api"}
	problems, _, _ := Draft(d)
	text := strings.Join(problems, "\n")
	for _, want := range []string{"验收项 11 > 8", "估计行数 950 > 800", "层数 3 > 2"} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q in:\n%s", want, text)
		}
	}
	if len(problems) != 3 {
		t.Errorf("exactly the three unmet criteria, got %d:\n%s", len(problems), text)
	}
}

func TestDraftRejectsTooManyAcceptanceItems(t *testing.T) {
	for n, reject := range map[int]bool{8: false, 9: true} {
		d := readyDraft()
		d.Size, d.SingleStep = model.SizeM, nil
		d.Spec.Outcome = outcomes(n)
		text := joined(d)
		if got := text != ""; got != reject {
			t.Errorf("%d items: rejected=%v %q", n, got, text)
		}
		if reject && !strings.Contains(text, fmt.Sprintf("验收项 %d > 8", n)) {
			t.Errorf("%q", text)
		}
	}
}

func TestDraftRejectsMixedKindOrLayers(t *testing.T) {
	for _, tc := range []struct {
		name   string
		kind   string
		layers []string
		want   string
	}{
		{"three layers", "behavior", []string{"data", "api", "page"}, "层数 3 > 2"},
		{"duplicates count once", "behavior", []string{"api", "api", "data"}, ""},
		{"two layers", "behavior", []string{"data", "api"}, ""},
		{"no layers", "behavior", nil, "层数"},
		{"refactor mixed with behavior", "refactor+behavior", []string{"api"}, "kind"},
		{"migration and behavior", "behavior,migration", []string{"api"}, "kind"},
		{"kind missing", "", []string{"api"}, "kind"},
		{"kind unknown", "feature", []string{"api"}, "kind"},
		{"pure refactor", "refactor", []string{"api"}, ""},
		{"pure migration", "migration", []string{"data"}, ""},
	} {
		d := readyDraft()
		d.Kind, d.Layers = tc.kind, tc.layers
		text := joined(d)
		if tc.want == "" && text != "" || tc.want != "" && !strings.Contains(text, tc.want) {
			t.Errorf("%s: want %q, got %q", tc.name, tc.want, text)
		}
	}
}

func TestDraftRejectsUnexecutableAcceptance(t *testing.T) {
	d := readyDraft()
	d.Size, d.SingleStep = model.SizeM, nil
	d.Spec.Outcome = outcomes(3)
	d.Spec.Outcome[1].VerifyDetail = " " // a test with nothing named to run
	d.Spec.Outcome[2].Verify, d.Spec.Outcome[2].VerifyDetail = "", "looks fine"
	text := joined(d)
	if !strings.Contains(text, "验收项 A2 不可执行") || !strings.Contains(text, "验收项 A3 不可执行") || strings.Contains(text, "验收项 A1 不可执行") {
		t.Errorf("A2 and A3 are unexecutable, A1 is fine:\n%s", text)
	}
}

// Whatever can only be judged by reading must say so: verify=reading is the
// reviewer mark and is accepted; an item with no mark at all is told to use it.
func TestDraftReaderAcceptanceNeedsReviewerVerify(t *testing.T) {
	d := readyDraft()
	a := &d.Spec.Outcome[0]
	a.Verify, a.VerifyDetail, a.SandboxOK = model.VerifyReading, "read the log format", false
	if text := joined(d); text != "" {
		t.Errorf("a reviewer-marked item is accepted: %q", text)
	}
	a.Verify = ""
	if text := joined(d); !strings.Contains(text, "verify=reading") {
		t.Errorf("an item with no executable check must be told to mark verify=reading (reviewer): %q", text)
	}
}
