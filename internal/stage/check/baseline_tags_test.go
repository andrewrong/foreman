package check

import (
	"context"
	"slices"
	"testing"

	"github.com/andrewrong/foreman/internal/spec/model"
)

// taggedBase fails on the default branch, and only builds with -tags=pgtest.
const taggedBase = `//go:build pgtest

package sum

import "testing"

func TestTagged(t *testing.T) { t.Fatal("broken on the base") }
`

// test:base-rerun-keeps-build-tags (D-355 3): the rerun on the base uses the
// -tags of the command that failed, so a tagged test broken on the base is
// found there and does not fail the step.
func TestBaseRerunKeepsBuildTags(t *testing.T) {
	t.Parallel()
	for name, argv := range map[string][]string{
		"flag with value":     {"go", "test", "-tags=pgtest", "./..."},
		"flag then value":     {"go", "test", "--tags", "pgtest", "./..."},
		"quoted inside shell": {"sh", "-c", "go test -tags 'pgtest' ./..."},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := newWorldSeeded(t, nil, map[string]string{"sum.go": sumGo("a + b"), "tagged_test.go": taggedBase})
			fr := &fakeRouting{}
			w.env.Routing = fr
			w.commit(map[string]string{"extra.go": "package sum\n"})
			req := w.req()
			req.Commands = [][]string{argv}
			ev, err := Run(context.Background(), w.env, req)
			if err != nil || ev.Name != model.EventCheckPass {
				t.Fatalf("event %+v err %v, want pass: TestTagged fails on the base too", ev, err)
			}
			if len(fr.main) != 1 || !slices.Equal(fr.main[0].Failures[0].Tests, []string{"TestTagged"}) {
				t.Errorf("main failures %+v, want TestTagged", fr.main)
			}
		})
	}
}
