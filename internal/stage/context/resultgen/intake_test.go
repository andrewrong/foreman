package main

import (
	"bytes"
	"os"
	"strings"
	"testing"
)

func TestIntakeDocGenerated(t *testing.T) {
	proto, err := os.ReadFile("../../../../spec/design/protocol-intake.yaml")
	if err != nil {
		t.Fatal(err)
	}
	ents, err := os.ReadFile("../../../../spec/design/entities.yaml")
	if err != nil {
		t.Fatal(err)
	}
	want, err := generateIntake(proto, ents)
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile("../intakedoc_gen.go")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatal("internal/stage/context/intakedoc_gen.go is stale: run `go generate ./internal/stage/context`")
	}
	if strings.Contains(string(want), "invalid_small_without_step") || strings.Contains(string(want), "`bug`") {
		t.Error("an invalid example or a bug-only field reached the generated intake doc")
	}
	if !strings.Contains(string(want), "`single_step`") || !strings.Contains(string(want), "`sandbox_ok`") {
		t.Error("draft.json or Spec fields are missing from the generated intake doc")
	}
}

func TestIntakeDocGeneratorRejectsIncompleteSpecs(t *testing.T) {
	if _, err := generateIntake([]byte("file: {fields: []}\n"), []byte("entities: []\n")); err == nil {
		t.Error("protocol without draft.json fields accepted")
	}
	proto := []byte("file:\n  fields:\n    - {name: ready, type: bool, required: true}\nexamples: []\n")
	if _, err := generateIntake(proto, []byte("entities: []\n")); err == nil {
		t.Error("entities without E-SPEC accepted")
	}
}
