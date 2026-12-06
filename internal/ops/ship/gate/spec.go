package gate

import (
	"context"
)

// Regenerate rewrites the generated test index (spec/tests.yaml).
func (g *Gate) Regenerate(ctx context.Context) error {
	return g.step(ctx, "testtrace --write", nil, "sh", "-c", "ruby tools/testtrace.rb --write </dev/null")
}

// Lint runs the spec package tests (spec lint and the state-table checks).
func (g *Gate) Lint(ctx context.Context) error {
	return g.step(ctx, "spec lint", []string{"GOMAXPROCS=2"}, "go", "test", "-count=1", "./internal/spec/...")
}
