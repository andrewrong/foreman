package integrate

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/spec/model"
	wsintegrate "github.com/andrewrong/foreman/internal/workspace/integrate"
	"github.com/andrewrong/foreman/internal/workspace/leaks"
	"github.com/andrewrong/privguard"
)

// Private strings are built at run time: this file must not contain what the
// scanner looks for (privguard.yaml P2).
func localTerm() string { return "zq" + "gateway-alias" }
func homePath() string  { return "/" + "Us" + "ers/" + "someone/proj" }

func (w *world) remoteHas(branch string) bool {
	w.t.Helper()
	_, err := w.git.Line(context.Background(), w.remote, "rev-parse", "--verify", "--quiet", "refs/heads/"+branch)
	return err == nil
}

// test:push-refused-on-private-diff (D-126 1): a session commit that adds a
// line with a local term, or a user-home path, is never pushed. The attempt
// ends in l1_fail (S31: check findings and a fix step, counted by fix_steps),
// the finding names file:line and rule, and nothing that matched appears in
// it. A clean commit pushes.
func TestPushRefusedOnPrivateDiff(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	w := newWorldWith(t, map[string]string{
		"notes.txt": "alpha\nbeta\nsee " + localTerm() + " here\n",
		"paths.txt": "x\ncfg: " + homePath() + "\n",
		"clean.txt": "nothing private\n",
	})
	if err := os.WriteFile(w.termsPath, []byte("# owner terms\n"+localTerm()+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	res, err := Run(ctx, w.env, w.req(false, 0))
	if err != nil {
		t.Fatalf("a refusal is an event, not an error: %v", err)
	}
	ev := res.Event
	if ev == nil || ev.Name != model.EventL1Fail || res.Pushed || res.PR != 0 {
		t.Fatalf("result %+v event %+v, want l1_fail and nothing pushed", res, ev)
	}
	if w.remoteHas("foreman/r1") {
		t.Fatal("the branch reached the remote although its diff holds private text")
	}
	for _, want := range []string{"notes.txt@", ":3: owner-literal [P2]", "paths.txt@", ":2: abs-path [P2]"} {
		if !strings.Contains(ev.LogTail, want) {
			t.Errorf("finding %q missing from:\n%s", want, ev.LogTail)
		}
	}
	if strings.Contains(ev.LogTail, "clean.txt") || strings.Contains(ev.LogTail, "marker") || !strings.Contains(ev.LogTail, leaks.MarkRule) {
		t.Errorf("a clean file was reported, or a mark taught:\n%s", ev.LogTail)
	}
	// What the state machine stores is privguard.Redact of these texts (C-09):
	// the findings must survive it unchanged, or the coder could not act on them.
	if privguard.Redact(ev.LogTail) != ev.LogTail {
		t.Errorf("the finding text is altered by the sink's redaction:\n%s", ev.LogTail)
	}
	everything := ev.LogTail + strings.Join(ev.FailingTests, "") + ev.Detail + ev.Note
	for _, secret := range []string{localTerm(), homePath(), "someone"} {
		if strings.Contains(everything, secret) {
			t.Errorf("the finding repeats matched text %q", secret)
		}
	}

	// The same call keeps refusing until the diff is clean.
	if res, err = Run(ctx, w.env, w.req(false, 0)); err != nil || res.Event == nil || res.Pushed || w.remoteHas("foreman/r1") {
		t.Fatalf("second attempt: %+v err %v", res, err)
	}

	// An unreadable terms list stops the push without blaming the coder: an
	// error, not l1_fail.
	if err := os.Remove(w.termsPath); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(w.termsPath, 0o700); err != nil {
		t.Fatal(err)
	}
	if res, err = Run(ctx, w.env, w.req(false, 0)); err == nil || res.Event != nil || w.remoteHas("foreman/r1") {
		t.Fatalf("an unreadable terms list must fail closed with an error: %+v err %v", res, err)
	}
	if strings.Contains(err.Error(), localTerm()) || strings.Contains(err.Error(), filepath.Base(w.termsPath)+"/") {
		t.Errorf("error leaks: %v", err)
	}
}

// D-131 2: the line a later step removes is still in the history the push
// would publish, so the push is refused although the net diff is clean.
func TestPushRefusedWhenALaterStepRemovesTheLine(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	w := newWorldWith(t, map[string]string{"notes.txt": "alpha\nsee " + localTerm() + "\n"})
	if err := os.WriteFile(w.termsPath, []byte(localTerm()+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(w.sess.Dir, "notes.txt"), []byte("alpha\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"add", "-A"}, {"commit", "-q", "-m", "remove it"}} {
		if _, err := w.git.Run(ctx, w.sess.Dir, args...); err != nil {
			t.Fatal(err)
		}
	}
	ref := wsintegrate.StepRefPrefix + "steps/r1/S2"
	if _, err := w.integ.FetchFromSession(ctx, w.sess.Dir, w.sess.Branch, ref); err != nil {
		t.Fatal(err)
	}
	if _, err := w.integ.SquashMergeBack(ctx, wsintegrate.MergeSpec{ReqID: "r1", StepID: "r1/S2", StepRef: ref, Subject: "remove"}); err != nil {
		t.Fatal(err)
	}
	res, err := Run(ctx, w.env, w.req(false, 0))
	if err != nil || res.Event == nil || res.Event.Name != model.EventL1Fail || res.Pushed || w.remoteHas("foreman/r1") {
		t.Fatalf("result %+v err %v, want l1_fail and nothing pushed", res, err)
	}
	if !strings.Contains(res.Event.LogTail, "notes.txt@") || strings.Contains(res.Event.LogTail, localTerm()) {
		t.Errorf("finding:\n%s", res.Event.LogTail)
	}
}

func TestPushGatePassesACleanDiff(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	if err := os.WriteFile(w.termsPath, []byte(localTerm()+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	res, err := Run(context.Background(), w.env, w.req(false, 0))
	if err != nil || res.Event != nil || !res.Pushed || !w.remoteHas("foreman/r1") {
		t.Fatalf("a clean diff must push: %+v err %v", res, err)
	}
}

// D-654: a value that only the resolution of a merge commit brings in is in no
// parent's diff; the push is refused all the same.
func TestPushRefusedWhenAMergeCommitBringsInTheValue(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	w := newWorld(t)
	if err := os.WriteFile(w.termsPath, []byte(localTerm()+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	git := func(args ...string) {
		t.Helper()
		if _, err := w.git.Run(ctx, w.integ.Path, args...); err != nil {
			t.Fatal(err)
		}
	}
	write := func(name, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(w.integ.Path, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		git("add", "-A")
	}
	git("checkout", "-q", "-b", "side", "foreman/r1")
	write("side.txt", "side\n")
	git("commit", "-q", "-m", "side")
	git("checkout", "-q", "foreman/r1")
	git("merge", "--no-ff", "--no-commit", "side")
	write("resolved.txt", "see "+localTerm()+"\n")
	git("commit", "-q", "-m", "merge side")

	res, err := Run(ctx, w.env, w.req(false, 0))
	if err != nil || res.Event == nil || res.Event.Name != model.EventL1Fail || res.Pushed || w.remoteHas("foreman/r1") {
		t.Fatalf("result %+v err %v, want l1_fail and nothing pushed", res, err)
	}
	if !strings.Contains(res.Event.LogTail, "resolved.txt@") || strings.Contains(res.Event.LogTail, localTerm()) {
		t.Errorf("finding:\n%s", res.Event.LogTail)
	}
}

// D-654: a phone number in the PR text is masked before it reaches GitHub.
func TestPrTextMasksPhoneNumber(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	if err := os.WriteFile(w.termsPath, []byte(localTerm()+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	phone := "139" + "2468" + "1357" // invented, built at run time (P2)
	r := w.req(false, 0)
	r.Title, r.Body = "r1: call "+phone, "contact "+phone+" about it"
	if res, err := Run(context.Background(), w.env, r); err != nil || res.PR == 0 {
		t.Fatalf("%+v err %v", res, err)
	}
	sent := w.gh.pr.Title + "\n" + w.gh.createdBody
	if strings.Count(sent, "[该行含敏感内容，已隐去]") != 2 {
		t.Fatalf("PR text did not reach GitHub:\n%s", sent)
	}
	if strings.Contains(sent, phone) {
		t.Errorf("the phone number reached GitHub:\n%s", sent)
	}
}
