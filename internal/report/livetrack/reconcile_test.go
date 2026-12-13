package livetrack

import (
	"context"
	"slices"
	"testing"
)

// test:live-reconcile-marks-carried (D-416): Reconcile marks live, with the
// commit the answer names and how = deploy, exactly the pending requirements
// the answer says a deployed commit carries; the question it is asked holds the
// merge commit and the files, across all projects when none is named.
func TestLiveReconcileMarksCarried(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	r.merged("R-demo-1", "加缓存", "aaa", "internal/x/x.go")
	r.merged("R-demo-2", "加日志", "bbb", "internal/y/y.go")
	r.merged("R-other-1", "别的项目", "ccc", "main.go")

	var asked []string
	carried := func(_ context.Context, p Pending) (string, bool, error) {
		asked = append(asked, p.Project+":"+p.MergeSHA+":"+p.Files[0])
		if p.MergeSHA == "bbb" {
			return "", false, nil
		}
		return "deployed-" + p.MergeSHA, true, nil
	}
	got, err := r.tr.Reconcile(ctx, "", carried)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(titles(got), []string{"加缓存", "别的项目"}) {
		t.Fatalf("made live: %v", titles(got))
	}
	for id, want := range map[string][3]string{
		"R-demo-1":  {"live", "deploy", "deployed-aaa"},
		"R-demo-2":  {"pending", "", ""},
		"R-other-1": {"live", "deploy", "deployed-ccc"},
	} {
		s, h, c := r.row(id)
		if [3]string{s, h, c} != want {
			t.Errorf("%s = %s/%s/%s, want %v", id, s, h, c, want)
		}
	}
	if !slices.Contains(asked, "demo:aaa:internal/x/x.go") || len(asked) != 3 {
		t.Fatalf("asked: %v", asked)
	}

	asked = nil // a named project asks only its own, and live rows are not asked again
	if _, err := r.tr.Reconcile(ctx, "other", carried); err != nil || len(asked) != 0 {
		t.Fatalf("second pass asked %v (%v)", asked, err)
	}
}
