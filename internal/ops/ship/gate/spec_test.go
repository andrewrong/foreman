package gate

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

// test:ship-gate-spec-tools (D-267): Regenerate runs the repository's testtrace
// script with --write and fails when it fails; Lint runs the spec package tests
// and fails when one fails.
func TestShipGateSpecTools(t *testing.T) {
	r := newRepo(t)
	ctx := context.Background()
	r.write("tools/testtrace.rb", "File.write('regenerated', ARGV.join(' '))\n")
	if err := r.g.Regenerate(ctx); err != nil {
		t.Fatalf("Regenerate: %v", err)
	}
	got, err := os.ReadFile(filepath.Join(r.dir, "regenerated"))
	if err != nil || string(got) != "--write" {
		t.Errorf("testtrace not run with --write: %q %v", got, err)
	}
	r.write("tools/testtrace.rb", "exit 3\n")
	if err := r.g.Regenerate(ctx); err == nil {
		t.Error("failing testtrace accepted")
	}
	r.write("internal/spec/s/s_test.go", "package s\n\nimport \"testing\"\n\nfunc TestX(t *testing.T) { t.Fatal(\"broken spec\") }\n")
	if err := r.g.Lint(ctx); err == nil {
		t.Error("failing spec test accepted")
	}
	r.write("internal/spec/s/s_test.go", "package s\n\nimport \"testing\"\n\nfunc TestX(t *testing.T) {}\n")
	if err := r.g.Lint(ctx); err != nil {
		t.Errorf("Lint: %v", err)
	}
}
