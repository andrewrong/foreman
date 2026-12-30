package integrate

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	wsintegrate "github.com/andrewrong/foreman/internal/workspace/integrate"
)

// stepWithTrailer commits in the session and merges the commit back as step id.
func (w *world) stepWithTrailer(id, file, message string) {
	w.t.Helper()
	ctx := context.Background()
	if err := os.WriteFile(filepath.Join(w.sess.Dir, file), []byte(id+"\n"), 0o600); err != nil {
		w.t.Fatal(err)
	}
	for _, args := range [][]string{{"add", "-A"}, {"commit", "-q", "-m", message}} {
		if _, err := w.git.Run(ctx, w.sess.Dir, args...); err != nil {
			w.t.Fatal(err)
		}
	}
	ref := wsintegrate.StepRefPrefix + "steps/r1/" + id
	if _, err := w.integ.FetchFromSession(ctx, w.sess.Dir, w.sess.Branch, ref); err != nil {
		w.t.Fatal(err)
	}
	res, err := w.integ.SquashMergeBack(ctx, wsintegrate.MergeSpec{ReqID: "r1", StepID: "r1/" + id, StepRef: ref, Subject: "step " + id})
	if err != nil {
		w.t.Fatal(err)
	}
	w.headSHA = res.SHA
}

func (w *world) bodyReq() Request {
	req := w.req(false, 0)
	req.Body, req.BodyAppend = "Retire a contract.", "Contracts: unchanged\nCloses #1"
	req.BodyMustMatch = []string{`^Contracts: `}
	return req
}

// test:pr-body-line-from-trailer (D-137 1-3): the PR-Body trailers of the
// requirement's commits replace the append line of the same prefix (last one
// wins) and add the other lines; the result is still matched.
func TestPrBodyLineFromTrailer(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	ctx := context.Background()
	w.stepWithTrailer("S2", "c.txt", "retire\n\nPR-Body: Contracts: held v1 retired\nPR-Body: Docs: updated")
	w.stepWithTrailer("S3", "d.txt", "retire more\n\nPR-Body: Contracts: held v1 retired, quotes v2 retired")

	res, err := Run(ctx, w.env, w.bodyReq())
	if err != nil || res.Event != nil || res.PR != 7 {
		t.Fatalf("run: %+v err %v", res, err)
	}
	want := "Retire a contract.\n\nContracts: held v1 retired, quotes v2 retired\nCloses #1\nDocs: updated\n"
	if w.gh.createdBody != want {
		t.Errorf("PR body = %q, want %q", w.gh.createdBody, want)
	}

	if got := ComposeBody("G", "Contracts: unchanged", nil); got != "G\n\nContracts: unchanged\n" {
		t.Errorf("no trailer lines leave the append alone: %q", got)
	}
	if got := ComposeBody("G", "", []string{"A: 1"}); got != "G\n\nA: 1\n" {
		t.Errorf("a trailer line without an append: %q", got)
	}
}

// test:pr-body-updated-on-open-pr (D-137 4): an open PR whose body differs
// from the newly computed one gets the new body through the forge, once; a
// body that misses pr.body_must_match is not sent.
func TestPrBodyUpdatedOnOpenPr(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	ctx := context.Background()
	patches := func() int {
		n := 0
		for _, r := range w.gh.requests {
			if r == "PATCH /repos/acme/widgets/pulls/7" {
				n++
			}
		}
		return n
	}
	if res, err := Run(ctx, w.env, w.bodyReq()); err != nil || res.PR != 7 {
		t.Fatalf("create: %+v err %v", res, err)
	}
	if !strings.Contains(w.gh.pr.Body, "Contracts: unchanged") || patches() != 0 {
		t.Fatalf("created body %q, patches %d", w.gh.pr.Body, patches())
	}

	w.stepWithTrailer("S2", "c.txt", "retire\n\nPR-Body: Contracts: held v1 retired")
	req := w.bodyReq()
	req.PR = 7
	if res, err := Run(ctx, w.env, req); err != nil || res.Event != nil {
		t.Fatalf("update: %+v err %v", res, err)
	}
	if patches() != 1 || !strings.Contains(w.gh.pr.Body, "Contracts: held v1 retired") || strings.Contains(w.gh.pr.Body, "unchanged") {
		t.Fatalf("open PR body not updated: %q, patches %d", w.gh.pr.Body, patches())
	}
	if _, err := Run(ctx, w.env, req); err != nil || patches() != 1 {
		t.Fatalf("an unchanged body must not be sent again: err %v, patches %d", err, patches())
	}

	req.BodyMustMatch = []string{`^Nope: `}
	w.gh.pr.Body = "old"
	res, err := Run(ctx, w.env, req)
	if err != nil || res.Event == nil || patches() != 1 || w.gh.pr.Body != "old" {
		t.Fatalf("a non-matching body must fail without an update: %+v err %v patches %d", res, err, patches())
	}
}

// test:pr-body-updated-before-push: a changed requirement branch with an open
// PR gets its new body before the push, so CI started by the push reads it.
func TestPrBodyUpdatedBeforePush(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	ctx := context.Background()
	if res, err := Run(ctx, w.env, w.bodyReq()); err != nil || res.PR != 7 {
		t.Fatalf("create: %+v err %v", res, err)
	}
	pushed, err := w.git.Line(ctx, w.remote, "rev-parse", "refs/heads/foreman/r1")
	if err != nil {
		t.Fatal(err)
	}
	w.stepWithTrailer("S2", "c.txt", "retire\n\nPR-Body: Contracts: held v1 retired")
	req := w.bodyReq()
	req.PR, req.PushedHead = 7, pushed
	if res, err := Run(ctx, w.env, req); err != nil || res.Event != nil || !res.Pushed {
		t.Fatalf("update: %+v err %v", res, err)
	}
	if !strings.Contains(w.gh.pr.Body, "held v1 retired") {
		t.Fatalf("body not updated: %q", w.gh.pr.Body)
	}
	if w.gh.patchSawRemote != pushed {
		t.Errorf("the body was edited after the push: remote tip %q at PATCH, want the old tip %q", w.gh.patchSawRemote, pushed)
	}
}

// trailerOnlyStep commits no file in the session, only a message, and merges
// it back as step id (a repair round that fixes just the PR body).
func (w *world) trailerOnlyStep(id, message string) {
	w.t.Helper()
	ctx := context.Background()
	if _, err := w.git.Run(ctx, w.sess.Dir, "commit", "-q", "--allow-empty", "-m", message); err != nil {
		w.t.Fatal(err)
	}
	ref := wsintegrate.StepRefPrefix + "steps/r1/" + id
	if _, err := w.integ.FetchFromSession(ctx, w.sess.Dir, w.sess.Branch, ref); err != nil {
		w.t.Fatal(err)
	}
	res, err := w.integ.SquashMergeBack(ctx, wsintegrate.MergeSpec{ReqID: "r1", StepID: "r1/" + id, StepRef: ref, Subject: "step " + id})
	if err != nil {
		w.t.Fatal(err)
	}
	w.headSHA = res.SHA
}

// test:pr-body-corrected-by-trailer-only-step (D-605): a repair round whose only
// output is an empty commit with a corrected PR-Body line replaces the bad line
// in the open PR's body on the next poll.
func TestPrBodyCorrectedByTrailerOnlyStep(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	ctx := context.Background()
	w.stepWithTrailer("S2", "c.txt", "retire\n\nPR-Body: Contracts: additions only (x)")
	if res, err := Run(ctx, w.env, w.bodyReq()); err != nil || res.PR != 7 {
		t.Fatalf("create: %+v err %v", res, err)
	}
	if !strings.Contains(w.gh.pr.Body, "Contracts: additions only (x)") {
		t.Fatalf("created body %q", w.gh.pr.Body)
	}

	w.trailerOnlyStep("S3", "fix body\n\nPR-Body: Contracts: unchanged")
	req := w.bodyReq()
	req.PR = 7
	if res, err := Run(ctx, w.env, req); err != nil || res.Event != nil {
		t.Fatalf("update: %+v err %v", res, err)
	}
	if strings.Contains(w.gh.pr.Body, "additions only") || !strings.Contains(w.gh.pr.Body, "Contracts: unchanged") {
		t.Fatalf("PR body not corrected: %q", w.gh.pr.Body)
	}
}
