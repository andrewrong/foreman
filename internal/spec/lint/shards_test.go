package lint

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Active decisions older than the live file live in spec/decisions/D-<lo>-<hi>.yaml
// (D-576): frozen id ranges that, with decisions.yaml and decisions-archive/, are one decision set.
const (
	activeShard = "decisions/D-001-200.yaml"
	liveBody    = "decisions:\n  - {id: D-300, enforced_by: \"test:live-thing\", supersedes: D-001, amends: D-002, status: active}\n"
	frozenBody  = "decisions:\n  - {id: D-001, enforced_by: \"test:old-thing\", status: superseded}\n" +
		"  - {id: D-002, enforced_by: \"test:mid-thing\", status: active}\n"
)

// test:lint-active-shards-one-decision-set (D-576)
func TestLintActiveShardsOneDecisionSet(t *testing.T) {
	dir := writeSpec(t, map[string]string{"decisions.yaml": liveBody, activeShard: frozenBody})
	if fs := Lint(dir); len(fs) != 0 {
		t.Fatalf("supersedes and amends refs must resolve into an active shard, got %v", fs)
	}
	fs := Lint(writeSpec(t, map[string]string{"decisions.yaml": liveBody}))
	if !hasFinding(fs, "F7", "D-300") {
		t.Fatalf("without the shard the refs must dangle, got %v", fs)
	}
	// an id in a shard and in the live file, or in a shard and the archive, is one id twice
	dup := liveBody + "  - {id: D-002, enforced_by: none, status: active}\n"
	fs = Lint(writeSpec(t, map[string]string{"decisions.yaml": dup, activeShard: frozenBody}))
	if !hasFinding(fs, "F1", "D-002") {
		t.Fatalf("an id in the live file and a shard must be reported, got %v", fs)
	}
	fs = Lint(writeSpec(t, map[string]string{
		"decisions.yaml": liveBody, activeShard: frozenBody,
		"decisions-archive/D-001-200.yaml": "decisions:\n  - {id: D-002, enforced_by: none, status: superseded}\n",
	}))
	if !hasFinding(fs, "F1", "D-002") {
		t.Fatalf("an id in a shard and the archive must be reported, got %v", fs)
	}
}

// test:lint-active-shard-range (D-576)
func TestLintActiveShardRange(t *testing.T) {
	out := frozenBody + "  - {id: D-250, enforced_by: none, status: active}\n"
	fs := Lint(writeSpec(t, map[string]string{"decisions.yaml": liveBody, activeShard: out}))
	if !hasFinding(fs, "F7", "D-250") {
		t.Fatalf("an id outside its shard's range must be reported, got %v", fs)
	}
	fs = Lint(writeSpec(t, map[string]string{"decisions.yaml": liveBody, "decisions/old.yaml": frozenBody}))
	if !hasFinding(fs, "F7", "") {
		t.Fatalf("a shard name that is not D-<first>-<last>.yaml must be reported, got %v", fs)
	}
	// an append that lands in a frozen id range of the live file is the mistake the split must stop
	low := "decisions:\n  - {id: D-150, enforced_by: none, status: active}\n"
	fs = Lint(writeSpec(t, map[string]string{"decisions.yaml": low, activeShard: frozenBody}))
	if !hasFinding(fs, "F7", "D-150") {
		t.Fatalf("a live entry inside a frozen shard range must be reported, got %v", fs)
	}
}

// test:lint-active-shards-end-markers-and-f11 (D-576)
func TestLintActiveShardsEndMarkersAndF11(t *testing.T) {
	fs := checkDecisionEnds([]specFile{{rel: "decisions/D-201-400.yaml", raw: []byte("decisions:\n" + entry("D-210", ""))}})
	if !hasFinding(fs, "F7", "D-210") {
		t.Fatalf("the end-marker rule must also run on active shards, got %v", fs)
	}
	got := driftFixture(t, map[string]string{
		"spec/decisions.yaml": "decisions:\n  - {id: D-300, status: active}\n",
		"spec/" + activeShard: "decisions:\n  - {id: D-001, status: superseded}\n",
		"docs/dev/plan.md":    "old D-001\n",
	})
	if len(got) != 1 || !strings.Contains(got[0], "D-001") {
		t.Fatalf("plan.md citing a superseded decision in a shard must be reported, got %q", got)
	}
	// F11 reads an active shard: its test: name has no Go test and is not retired
	specDir, root := codeRoot(t, liveBody, "TestLiveThing")
	if err := os.MkdirAll(filepath.Join(specDir, "decisions"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(specDir, activeShard), []byte(frozenBody), 0o644); err != nil {
		t.Fatal(err)
	}
	if f11 := CheckTestsInCode(specDir, root); !hasFinding(f11, "F11", "D-002") {
		t.Fatalf("F11 must cover active shards, got %v", f11)
	}
}

// test:lint-decision-file-size-guard (D-576)
func TestLintDecisionFileSizeGuard(t *testing.T) {
	pad := func(n int) string {
		return "decisions:\n  - id: D-300\n    statement: \"" + strings.Repeat("x", n) + "\"\n    enforced_by: none\n    status: active\n    # end D-300\n"
	}
	if fs := Lint(writeSpec(t, map[string]string{"decisions.yaml": pad(maxDecisionFileBytes - 1000)})); hasFinding(fs, "F7", "") {
		t.Fatalf("a file below the threshold must pass, got %v", fs)
	}
	for _, name := range []string{"decisions.yaml", "decisions/D-001-400.yaml", "decisions-archive/D-001-400.yaml"} {
		files := map[string]string{name: pad(maxDecisionFileBytes + 1000)}
		if name != "decisions.yaml" {
			files["decisions.yaml"] = "decisions: []\n"
		}
		var msg string
		for _, f := range Lint(writeSpec(t, files)) {
			if f.Rule == "F7" && f.File == name && strings.Contains(f.Message, "split") {
				msg = f.Message
			}
		}
		if msg == "" {
			t.Errorf("%s over the threshold must tell the next split to be made", name)
		}
	}
}
