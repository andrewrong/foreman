package main

import (
	"bytes"
	"os"
	"strings"
	"testing"
)

func TestResultDocGenerated(t *testing.T) {
	yamlData, err := os.ReadFile("../../../../spec/design/protocol-run.yaml")
	if err != nil {
		t.Fatal(err)
	}
	want, err := generate(yamlData)
	if err != nil {
		t.Fatal(err)
	}
	again, err := generate(yamlData)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(want, again) {
		t.Fatal("generator output is not deterministic")
	}
	got, err := os.ReadFile("../resultdoc_gen.go")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatal("internal/stage/context/resultdoc_gen.go is stale: run `go generate ./internal/stage/context`")
	}
	if strings.Contains(string(want), "invalid_reviewer_verdict") || strings.Contains(string(want), `"approve", "findings"`) {
		t.Error("an example marked invalid reached the generated file")
	}
}

func TestResultDocGeneratorRejectsSpecWithoutResult(t *testing.T) {
	if _, err := generate([]byte("files:\n  - id: PF-CTX\n    fields: []\n")); err == nil {
		t.Error("spec without PF-RESULT accepted")
	}
}

func TestPlanDocGenerated(t *testing.T) {
	yamlData, err := os.ReadFile("../../../../spec/design/protocol-plan.yaml")
	if err != nil {
		t.Fatal(err)
	}
	want, err := generatePlan(yamlData)
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile("../plandoc_gen.go")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatal("internal/stage/context/plandoc_gen.go is stale: run `go generate ./internal/stage/context`")
	}
	for _, s := range []string{"invalid_missing_step", "PV-4", "PV-9"} {
		if strings.Contains(string(want), s) {
			t.Errorf("%q must not reach the generated plan doc (invalid example, later phase, or an internal rule)", s)
		}
	}
	if !strings.Contains(string(want), "initial_split") || !strings.Contains(string(want), "replan_after_conflict") {
		t.Error("the valid examples are missing from the generated plan doc")
	}
}

func TestPlanDocGeneratorRejectsSpecWithoutFields(t *testing.T) {
	if _, err := generatePlan([]byte("fields: []\n")); err == nil {
		t.Error("spec without plan fields accepted")
	}
}
