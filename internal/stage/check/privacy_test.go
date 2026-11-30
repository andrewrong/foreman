package check

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/privguard"
	"github.com/andrewrong/foreman/internal/spec/model"
)

func localTerm() string { return "zq" + "gateway-alias" }
func homePath() string  { return "/" + "Us" + "ers/" + "someone/proj" }

// test:check-refuses-private-step-diff (D-131 1): a step whose commits add a
// line with a local term or a user-home path, or a forbidden file kind, fails
// the check before any L0 command runs, with file:line and rule and none of the
// matched text; a line added in one commit and removed in the next still fails
// (it is in the step's history); a clean step passes; an unreadable terms list
// is an error, not a verdict.
func TestCheckRefusesPrivateStepDiff(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	w := newWorld(t)
	terms := filepath.Join(w.root, "sensitive-terms.txt")
	if err := os.WriteFile(terms, []byte("# terms\n"+localTerm()+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// If L0 ran, this command could not start and the event would be infra.
	req := w.req()
	req.Commands = [][]string{{filepath.Join(w.root, "no-such-binary")}}

	w.commit(map[string]string{
		"sum.go":  sumGo("a + b") + "\n// see " + localTerm() + "\n",
		"cfg.txt": "x\ncfg: " + homePath() + "\n",
		"pic.png": "not really a picture\n",
	})
	ev, err := Run(ctx, w.env, req)
	if err != nil || ev.Name != model.EventCheckFail || len(ev.FailingTests) != 1 || ev.FailingTests[0] != "privguard" {
		t.Fatalf("event %+v err %v, want check_fail from privguard before L0", ev, err)
	}
	for _, want := range []string{"cfg.txt@", ":2: abs-path [P2]", "owner-literal [P2]", "pic.png@", "forbidden-file [P3]"} {
		if !strings.Contains(ev.LogTail, want) {
			t.Errorf("finding %q missing from:\n%s", want, ev.LogTail)
		}
	}
	if privguard.Redact(ev.LogTail) != ev.LogTail {
		t.Errorf("the finding text is altered by the sink's redaction:\n%s", ev.LogTail)
	}
	for _, secret := range []string{localTerm(), homePath(), "someone"} {
		if strings.Contains(ev.LogTail, secret) {
			t.Errorf("the finding repeats matched text %q", secret)
		}
	}

	// Removing the lines in a later commit does not clean the step's history.
	w.commit(map[string]string{"sum.go": sumGo("a + b"), "cfg.txt": "x\n"})
	if err := os.Remove(filepath.Join(w.sess.Dir, "pic.png")); err != nil {
		t.Fatal(err)
	}
	w.commit(nil)
	if ev, err = Run(ctx, w.env, req); err != nil || ev.Name != model.EventCheckFail {
		t.Fatalf("add-then-remove: %+v err %v, want check_fail", ev, err)
	}

	// An unreadable terms list stops the check without a verdict.
	if err := os.Remove(terms); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(terms, 0o700); err != nil {
		t.Fatal(err)
	}
	if ev, err = Run(ctx, w.env, req); err == nil || ev.Name != "" {
		t.Fatalf("unreadable terms list: %+v err %v, want an error and no event", ev, err)
	}
}

func TestCheckPrivacyScanPassesACleanStep(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	if err := os.WriteFile(filepath.Join(w.root, "sensitive-terms.txt"), []byte(localTerm()+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	w.commit(map[string]string{"sum.go": sumGo("a + b"), "sum_test.go": sumTest})
	ev, err := Run(context.Background(), w.env, w.req())
	if err != nil || ev.Name != model.EventCheckPass {
		t.Fatalf("event %+v err %v", ev, err)
	}
}
