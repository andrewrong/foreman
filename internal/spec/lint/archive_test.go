package lint

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The archive file (D-566) holds the superseded decisions; with decisions.yaml
// it is one decision set.
const shard = "decisions-archive/D-001-200.yaml"

const (
	archiveBody = "decisions:\n  - {id: D-001, enforced_by: \"test:old-thing\", status: superseded}\n"
	currentBody = "decisions:\n  - {id: D-002, enforced_by: \"test:new-thing\", supersedes: D-001, status: active}\n" +
		"  - {id: D-003, enforced_by: \"test:more-thing\", amends: D-001, status: active}\n"
)

// test:lint-archive-is-one-decision-set (D-566)
func TestLintArchiveIsOneDecisionSet(t *testing.T) {
	dir := writeSpec(t, map[string]string{"decisions.yaml": currentBody, shard: archiveBody})
	if fs := Lint(dir); len(fs) != 0 {
		t.Fatalf("supersedes and amends refs must resolve across the two files, got %v", fs)
	}
	// without the archive the same refs dangle: the check is real
	fs := Lint(writeSpec(t, map[string]string{"decisions.yaml": currentBody}))
	if !hasFinding(fs, "F7", "D-002") || !hasFinding(fs, "F7", "D-003") {
		t.Fatalf("a missing archive must leave the refs unresolved, got %v", fs)
	}
}

// test:lint-archive-id-in-one-file (D-566)
func TestLintArchiveIdInOneFile(t *testing.T) {
	both := currentBody + "  - {id: D-001, enforced_by: none, status: active}\n"
	fs := Lint(writeSpec(t, map[string]string{"decisions.yaml": both, shard: archiveBody}))
	if !hasFinding(fs, "F1", "D-001") {
		t.Fatalf("an id in both files must be reported, got %v", fs)
	}
	var msg string
	for _, f := range fs {
		if f.ID == "D-001" && f.Rule == "F1" {
			msg = f.Message
		}
	}
	if !strings.Contains(msg, "decisions.yaml") {
		t.Errorf("the finding must name the archive file, got %q", msg)
	}
}

// test:lint-archive-holds-only-superseded (D-566)
func TestLintArchiveHoldsOnlySuperseded(t *testing.T) {
	arch := "decisions:\n  - {id: D-001, enforced_by: none, status: active}\n"
	fs := Lint(writeSpec(t, map[string]string{"decisions.yaml": "decisions:\n  - {id: D-002, enforced_by: none, status: active}\n", shard: arch}))
	if !hasFinding(fs, "F7", "D-001") {
		t.Fatalf("an active entry in the archive must be reported, got %v", fs)
	}
}

// test:lint-archive-end-markers (D-566)
func TestLintArchiveEndMarkers(t *testing.T) {
	arch := "decisions:\n" + entry("D-210", "")
	fs := checkDecisionEnds([]specFile{{rel: shard, raw: []byte(arch)}})
	if !hasFinding(fs, "F7", "D-210") {
		t.Fatalf("the end-marker rule must also run on the archive, got %v", fs)
	}
}

// test:lint-archive-doc-drift-and-f11 (D-566)
func TestLintArchiveDocDriftAndF11(t *testing.T) {
	got := driftFixture(t, map[string]string{
		"spec/decisions.yaml": "decisions:\n  - {id: D-002, status: active}\n",
		"spec/" + shard:       "decisions:\n  - {id: D-001, status: superseded}\n",
		"docs/dev/plan.md":    "old D-001\n",
	})
	if len(got) != 1 || !strings.Contains(got[0], "D-001") {
		t.Fatalf("plan.md citing an archived decision must be reported, got %q", got)
	}
	// F11 sees a retirement whose target lives in the archive
	cur := "decisions:\n  - {id: D-002, enforced_by: \"test:new-thing\", retires_tests: [\"test:old-thing\"], supersedes: D-001, status: active}\n"
	specDir, root := codeRoot(t, cur, "TestNewThing")
	if err := os.MkdirAll(filepath.Join(specDir, "decisions-archive"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(specDir, shard), []byte("decisions:\n  - {id: D-001, enforced_by: \"test:old-thing\", status: superseded}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if fs := Lint(specDir); len(fs) != 0 {
		t.Fatalf("lint: %v", fs)
	}
	if fs := CheckTestsInCode(specDir, root); len(fs) != 0 {
		t.Fatalf("F11: %v", fs)
	}
}

// test:lint-archive-shard-range (D-566)
func TestLintArchiveShardRange(t *testing.T) {
	cur := map[string]string{"decisions.yaml": "decisions:\n  - {id: D-300, enforced_by: none, status: active}\n"}
	cur["decisions-archive/D-201-400.yaml"] = "decisions:\n  - {id: D-250, enforced_by: none, status: superseded}\n"
	cur["decisions-archive/D-001-200.yaml"] = "decisions:\n  - {id: D-250, enforced_by: none, status: superseded}\n"
	fs := Lint(writeSpec(t, cur))
	if !hasFinding(fs, "F7", "D-250") && !hasFinding(fs, "F1", "D-250") {
		t.Fatalf("an id outside its shard range or in two shards must be reported, got %v", fs)
	}
	cur = map[string]string{"decisions.yaml": cur["decisions.yaml"], "decisions-archive/D-001-200.yaml": "decisions:\n  - {id: D-250, enforced_by: none, status: superseded}\n"}
	fs = Lint(writeSpec(t, cur))
	if !hasFinding(fs, "F7", "D-250") {
		t.Fatalf("D-250 in the D-001-200 shard must be reported as out of range, got %v", fs)
	}
}
