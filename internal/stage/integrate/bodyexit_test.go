package integrate

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/spec/model"
	"github.com/andrewrong/foreman/internal/testkit"
	"github.com/andrewrong/privguard"
)

// test:pr-body-update-privacy (D-738): the body of an open PR is checked like a
// new one, on both ways it is sent (before the push and after it): a refused
// text sends no PATCH, a listed word reaches GitHub as a replaced line.
func TestPrBodyUpdatePrivacy(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	ctx := context.Background()
	if res, err := Run(ctx, w.env, w.bodyReq()); err != nil || res.PR != 7 {
		t.Fatalf("create: %+v err %v", res, err)
	}
	first := w.gh.pr.Body
	pushed, err := w.git.Line(ctx, w.remote, "rev-parse", "refs/heads/foreman/r1")
	if err != nil {
		t.Fatal(err)
	}
	w.stepWithTrailer("S2", "c.txt", "retire\n\nPR-Body: Contracts: held zorptag retired")
	req := w.bodyReq()
	req.PR, req.PushedHead = 7, pushed

	w.env.Check = checkerFunc(func(text string) error {
		if strings.Contains(text, "zorptag") {
			return &privguard.Refusal{}
		}
		return nil
	})
	_, err = Run(ctx, w.env, req)
	if reason, ok := model.ActionReason(err); !ok || strings.Contains(reason, "zorptag") {
		t.Fatalf("refused body: %v", err)
	}
	if w.gh.patchSawRemote != "" || w.gh.pr.Body != first {
		t.Fatalf("refused body was sent: %q", w.gh.pr.Body)
	}

	terms := filepath.Join(t.TempDir(), "terms.txt")
	testkit.WriteFile(t, terms, "zorptag\n")
	w.env.Check = privguard.TermsChecker{Path: terms}
	// A required line that was replaced fails its check instead (D-126 2).
	res, err := Run(ctx, w.env, req)
	if err != nil || res.Event == nil || res.Event.FailingTests[0] != "pr.body_must_match" || w.gh.pr.Body != first {
		t.Fatalf("redacted required line: %+v err %v body %q", res.Event, err, w.gh.pr.Body)
	}
	req.BodyMustMatch = nil
	if res, err := Run(ctx, w.env, req); err != nil || res.Event != nil {
		t.Fatalf("redacted update: %+v err %v", res, err)
	}
	if w.gh.patchSawRemote == "" || w.gh.pr.Body == first || strings.Contains(w.gh.pr.Body, "zorptag") {
		t.Errorf("redacted update: PATCH seen %q, body %q", w.gh.patchSawRemote, w.gh.pr.Body)
	}
}
