package suite

import (
	"context"
	"io"
	"slices"
	"strings"
	"testing"
)

type fakeRuns struct {
	passes  map[string]string
	did     []string
	onSlot  func()
	holding int
}

func (*fakeRuns) Cover(context.Context, Claim) ([]string, string, error) { return nil, "", nil }

func (f *fakeRuns) Slot(context.Context) (func(), error) {
	f.did = append(f.did, "slot")
	if f.onSlot != nil {
		f.onSlot()
	}
	f.holding++
	return func() { f.holding--; f.did = append(f.did, "release") }, nil
}

func (f *fakeRuns) Passed(_ context.Context, tree, key string) (string, bool) {
	by, ok := f.passes[tree+"/"+key]
	return by, ok
}

func (f *fakeRuns) Record(_ context.Context, tree, key, run string) {
	f.passes[tree+"/"+key] = "run " + run
}

func (f *fakeRuns) Forget(_ context.Context, tree string) { f.did = append(f.did, "forget "+tree) }

func TestSuitePassReusedOnlyForForemansOwnPass(t *testing.T) {
	ctx := context.Background()
	runs := &fakeRuns{passes: map[string]string{}}
	step := Step{Dir: ".", Argv: []string{"go", "test", "./..."}, Tree: "t1", Tools: "go1", RunID: "r1"}
	// enter runs one step to the given outcome and returns the reused run.
	enter := func(s Step, ok bool) string {
		t.Helper()
		var log strings.Builder
		by, done, err := s.Enter(ctx, runs, &log)
		if err != nil {
			t.Fatal(err)
		}
		if by == "" {
			done(ok, !ok)
		} else if !strings.Contains(log.String(), "run r1") || !strings.Contains(log.String(), s.Tree) {
			t.Errorf("the log does not name the run and tree: %q", log.String())
		}
		if runs.holding != 0 {
			t.Fatal("slot not released")
		}
		return by
	}
	if by := enter(step, false); by != "" {
		t.Fatalf("reused before anything ran: %q", by)
	}
	if by := enter(step, true); by != "" {
		t.Fatalf("a failure was reused: %q", by)
	}
	if !slices.Contains(runs.did, "forget t1") {
		t.Error("a failure must drop the tree's passes")
	}
	step.RunID = "r2"
	if by := enter(step, true); !strings.Contains(by, "go test ./... ") || !strings.Contains(by, "run r1") {
		t.Fatalf("a passed tree runs again: %q", by)
	}
	for name, s := range map[string]Step{
		"tree":                      {Dir: ".", Argv: step.Argv, Tree: "t2", Tools: "go1"},
		"tools":                     {Dir: ".", Argv: step.Argv, Tree: "t1", Tools: "go2"},
		"unkept acceptance command": {Dir: ".", Argv: step.Argv, Tree: "t1", Tools: "go1", Unkept: true},
	} {
		if by := enter(s, true); by != "" {
			t.Errorf("reused across another %s", name)
		}
	}
	// Not a suite: no slot, never reused.
	runs.did = nil
	vet := Step{Dir: ".", Argv: []string{"go", "vet", "./..."}, Tree: "t1"}
	enter(vet, true)
	if by := enter(vet, true); by != "" || len(runs.did) != 0 {
		t.Errorf("a non-suite command used the suite records: %q %v", by, runs.did)
	}
	// Another run passes the tree while this one waits for the slot.
	other := Step{Dir: ".", Argv: step.Argv, Tree: "t3", Tools: "go1"}
	runs.onSlot = func() { runs.Record(ctx, "t3", Key(".", step.Argv, "go1"), "r9") }
	by, done, err := other.Enter(ctx, runs, io.Discard)
	if err != nil || !strings.Contains(by, "run r9") || done != nil || runs.holding != 0 {
		t.Errorf("after the wait: by %q err %v holding %d", by, err, runs.holding)
	}
}
