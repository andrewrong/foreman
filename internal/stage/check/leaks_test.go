package check

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/spec/model"
	"github.com/andrewrong/foreman/internal/workspace/leaks"
	"github.com/andrewrong/privguard"
)

// test:check-gitleaks-refuses-and-rewrite-passes (D-704): what CI's gitleaks
// would reject, or a credential in a commit message, fails the check unquoted,
// unless a written reason (not a blank one) waives gitleaks; after a rewrite the
// check passes and the dirty commit is not in the head to be squashed.
func TestCheckGitleaksRefusesAndRewritePasses(t *testing.T) {
	t.Parallel()
	ctx, w := context.Background(), newWorld(t)
	w.env.Proof.Leaks = leaks.Scanner{}
	req := w.req()
	req.Commands = nil
	sum := sha256.Sum256([]byte("foreman fake credential"))
	value := base64.RawURLEncoding.EncodeToString(sum[:])
	w.commit(map[string]string{"cfg.txt": "api_" + `key = "` + value + `"` + "\n"})
	ev := checkWant(t, w.env, req, model.EventCheckFail)
	dirty := ev.Head
	for _, want := range []string{"cfg.txt@" + dirty[:8] + ":1", "generic-api-key [gitleaks]", "git reset --soft ", "Do not add a commit that removes"} {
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
	w.commit(map[string]string{"cfg.txt": "none\n"})
	ev = checkWant(t, w.env, req, model.EventCheckPass)
	if _, err := w.git.Run(ctx, w.integ.Path, "merge-base", "--is-ancestor", dirty, ev.Head); err == nil {
		t.Errorf("the dirty commit %s is still in the head to be merged", dirty[:8])
	}
	token := "ghp_" + hex.EncodeToString(sum[:])[:36]
	w.commitMsg("rotate "+token, map[string]string{"cfg.txt": "kept\n"})
	err := w.env.Proof.Scan(ctx, w.env.Gate, "r1", "r1/S1", w.sess.Dir, "HEAD~1", "HEAD")
	var said *privguard.Refusal
	if !errors.As(err, &said) || !strings.Contains(said.Report("step"), "commit:") || strings.Contains(said.Report("step"), token) {
		t.Errorf("want the message refused, named and not quoted: %v", err)
	}
}
