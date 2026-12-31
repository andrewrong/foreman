package check

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/spec/model"
	"github.com/andrewrong/foreman/internal/workspace/leaks"
)

// test:check-gitleaks-refuses-and-rewrite-passes (D-704): what CI's gitleaks
// would reject fails the check, without quoting it, unless a written reason
// waives the scan; after the coder rewrites the step the check passes and the
// dirty commit is not on the requirement branch.
func TestCheckGitleaksRefusesAndRewritePasses(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	w := newWorld(t)
	w.env.Proof.Leaks = leaks.Scanner{}
	req := w.req()
	req.Commands = nil
	// Built at run time: only gitleaks' generic rule rejects it (D-287 item 3).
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
	// The waiver, on the gate alone: a blank reason is none.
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
	// The squash is made from this head alone.
	if _, err := w.git.Run(ctx, w.integ.Path, "merge-base", "--is-ancestor", dirty, ev.Head); err == nil {
		t.Errorf("the dirty commit %s is still in the head to be merged", dirty[:8])
	}
}
