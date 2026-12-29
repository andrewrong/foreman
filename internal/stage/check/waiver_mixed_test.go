package check

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/spec/model"
)

// test:mixed-command-is-not-waived (D-683): a command that runs more than go
// test is not excused by go failures the base has too, so the other tool's new
// failure reaches the coder.
func TestMixedCommandIsNotWaived(t *testing.T) {
	t.Parallel()
	w, fr := brokenBase(t)
	w.commit(map[string]string{"extra.go": "package sum\n"})
	r := w.req()
	r.Commands = [][]string{{"sh", "-c", "go test ./...; echo 'vitest: 1 new failure'; exit 1"}}
	ev, err := Run(context.Background(), w.env, r)
	if err != nil || ev.Name != model.EventCheckFail {
		t.Fatalf("event %+v err %v, want check_fail", ev, err)
	}
	if !strings.Contains(ev.LogTail, "command: sh -c go test") || !strings.Contains(ev.LogTail, "vitest: 1 new failure") {
		t.Errorf("log tail %q does not give the coder the command and the other tool's failure", ev.LogTail)
	}
	if len(fr.main) != 0 || w.baseRerunDirExists() {
		t.Errorf("main %+v, rerun %v; want no excuse recorded and no base rerun", fr.main, w.baseRerunDirExists())
	}
}

// test:wrapped-go-test-is-still-waived (D-683): prefixes that only set up the
// environment keep a go test command excusable; anything else in the command
// does not.
func TestWrappedGoTestIsStillWaived(t *testing.T) {
	t.Parallel()
	fails := "--- FAIL: TestSum (0.00s)\nFAIL\texample.test/sum\t0.1s\nFAIL\n"
	for _, sc := range []struct {
		argv []string
		want bool
	}{
		{[]string{"go", "test", "./..."}, true},
		{[]string{"env", "PG=1", "go", "test", "-p", "4", "./..."}, true},
		{[]string{"mise", "exec", "go@1.27", "--", "go", "test", "./..."}, true},
		{[]string{"foreman", "cpu", "--", "go", "test", "./..."}, true},
		{[]string{"nice", "-n", "10", "go", "test", "./..."}, true},
		{[]string{"sh", "-c", "GOFLAGS=-mod=mod go test ./..."}, true},
		{[]string{"sh", "-c", "go test ./... && pnpm test"}, false},
		{[]string{"sh", "-c", "go test ./... || pytest"}, false},
		{[]string{"sh", "-c", "go test ./... | tee log"}, false},
		{[]string{"sh", "-c", "go test ./...\ntsc --noEmit"}, false},
		{[]string{"sh", "-c", "go test $(./list.sh)"}, false},
		{[]string{"sh", "scripts/test.sh"}, false},
		{[]string{"make", "test"}, false},
		{[]string{"go", "vet", "./..."}, false},
	} {
		j := l0Job{Head: "h", Route: func(context.Context, []string, []PkgFailure, string) Routed {
			return Routed{Handled: true, New: []string{}}
		}}
		ev, excused := failedCommand(context.Background(), j, sc.argv, 1, fails, fails)
		if excused != sc.want {
			t.Errorf("%q: excused %v, want %v", sc.argv, excused, sc.want)
		}
		if !sc.want && (ev.Name != model.EventCheckFail || !slices.Equal(ev.FailingTests, []string{"TestSum"})) {
			t.Errorf("%q: event %+v, want check_fail naming TestSum", sc.argv, ev)
		}
	}
}
