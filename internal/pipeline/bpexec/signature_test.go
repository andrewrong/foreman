package bpexec

import (
	"testing"

	"github.com/andrewrong/foreman/internal/spec/model"
)

// test:bpexec-signature-includes-reason (D-454 4, D-138 1): two different
// failures of one acceptance item are not the same failure; the same failure
// on another run (other digits) still is.
func TestBpexecSignatureIncludesReason(t *testing.T) {
	fail := func(tail string) model.Event {
		return model.Event{Name: model.EventCheckFail, FailingTests: []string{"acceptance-A5"}, LogTail: tail}
	}
	a := signature(fail("acceptance A5 failed: go test ./... -run X\n# go test ./...\n--- FAIL: TestX (0.01s)\n    x_test.go:12: got 1 want 2\n"))
	b := signature(fail("acceptance A5 failed: go test ./... -run X\n# go test ./...\nno test matches -run X; name your test X so the command selects it\n"))
	if a == b {
		t.Fatalf("two different reasons collide on %s", a)
	}
	c := signature(fail("acceptance A5 failed: go test ./... -run X\n# go test ./...\n--- FAIL: TestX (0.02s)\n    x_test.go:99: got 7 want 8\n"))
	if a != c {
		t.Fatalf("the same failure at other digits reads differently: %s vs %s", a, c)
	}
}
