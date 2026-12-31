package check

import (
	"context"
	"encoding/hex"
	"errors"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/spec/model"
	"github.com/andrewrong/foreman/internal/testkit"
	"github.com/andrewrong/foreman/internal/workspace/leaks"
	"github.com/andrewrong/privguard"
)

// test:check-gitleaks-refuses-and-rewrite-passes (D-704): what CI's gitleaks
// would reject, or a credential in a commit message, fails the check unquoted,
// unless a written reason (not a blank one) waives gitleaks; after a rewrite the
// gate passes and the dirty commit is no longer part of the branch.
func TestCheckGitleaksRefusesAndRewritePasses(t *testing.T) {
	t.Parallel()
	ctx, w := context.Background(), newWorld(t)
	w.env.Proof.Leaks = leaks.Scanner{}
	req := w.req()
	req.Commands = nil
	value, secret := testkit.FakeSecret()
	w.commit(map[string]string{"cfg.txt": secret})
	ev := checkWant(t, w.env, req, model.EventCheckFail)
	dirty := ev.Head
	for _, want := range []string{"cfg.txt@" + dirty[:8] + ":1", "generic-api-key [gitleaks]", "git reset --soft ", "Do not add a commit that removes", "plain git commit"} {
		if !strings.Contains(ev.LogTail, want) {
			t.Errorf("%q missing from:\n%s", want, ev.LogTail)
		}
	}
	if strings.Contains(ev.LogTail, value) {
		t.Errorf("the failure text quotes the value:\n%s", ev.LogTail)
	}
	for reason, refused := range map[string]bool{"  ": true, "fixtures only, no credential is handled here": false} {
		proof := w.env.Proof
		proof.LeaksWaived = reason
		if err := proof.Scan(ctx, w.env.Gate, "r1", "r1/S1", w.integ.Path, dirty+"~1", dirty); (err != nil) != refused {
			t.Errorf("waiver %q: err %v", reason, err)
		}
	}
	if _, err := w.git.Run(ctx, w.sess.Dir, "reset", "-q", "--soft", "HEAD~1"); err != nil {
		t.Fatal(err)
	}
	// TestBlueprintPrivacyGateRunsRecorded takes a rewritten step through to
	// the squash; here its range only has to pass the gate.
	scan := func() error { return w.env.Proof.Scan(ctx, w.env.Gate, "r1", "r1/S1", w.sess.Dir, "HEAD~1", "HEAD") }
	w.commit(map[string]string{"cfg.txt": "none\n"})
	if err := scan(); err != nil {
		t.Errorf("the rewritten commit: %v", err)
	}
	if _, err := w.git.Run(ctx, w.sess.Dir, "merge-base", "--is-ancestor", dirty, "HEAD"); err == nil {
		t.Errorf("the dirty commit %s is still in the branch", dirty[:8])
	}
	token := "ghp_" + hex.EncodeToString([]byte(value))[:36]
	w.commitMsg("rotate "+token, map[string]string{"cfg.txt": "kept\n"})
	err := scan()
	var said *privguard.Refusal
	if !errors.As(err, &said) || !strings.Contains(said.Report("step"), "commit:") || strings.Contains(said.Report("step"), token) {
		t.Errorf("want the message refused, named and not quoted: %v", err)
	}
}
