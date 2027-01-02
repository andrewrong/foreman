package merge

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/spec/model"
	"github.com/andrewrong/foreman/internal/testkit"
	wsgit "github.com/andrewrong/foreman/internal/workspace/git"
	wsintegrate "github.com/andrewrong/foreman/internal/workspace/integrate"
	"github.com/andrewrong/privguard"
)

// outside commits files on foreman/r1 on the remote, as a person with push
// access would, and returns the new head.
func (w *world) outside(files map[string]string) string {
	w.t.Helper()
	w.run("fetch", "-q", w.remote, "foreman/r1")
	w.run("checkout", "-q", "-f", "--detach", "FETCH_HEAD")
	w.write(files)
	w.run("add", "-A")
	w.run("commit", "-q", "-m", "made outside foreman")
	w.run("push", "-q", w.remote, "HEAD:refs/heads/foreman/r1")
	w.run("checkout", "-q", "main")
	return w.remoteSHA("refs/heads/foreman/r1")
}

// Built at run time: this file must not hold what the scanner looks for.
func privatePath() string { return "/" + "Us" + "ers/" + "someone/notes" }
func privateMail() string { return "someone@" + "corp-fixture.io" }

// test:merge-head-privacy-gate (D-740): a head foreman did not push is checked
// before it is merged. A finding merges nothing and hands over, naming
// file:line and the kind, never the matched text.
func TestMergeHeadPrivacyGate(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	w := newWorld(t, map[string]string{"c.txt": "c\n"})
	w.outside(map[string]string{"cfg.txt": "ok\ndir: " + privatePath() + "\n"})

	res, err := Run(ctx, w.env, w.req())
	if len(w.gh.merges) != 0 || res.Event != nil {
		t.Fatalf("a head with private text was merged: %+v, merges %v", res, w.gh.merges)
	}
	reason, ok := model.ActionReason(err)
	if !ok {
		t.Fatalf("want a hand-off, got %v", err)
	}
	for _, want := range []string{"cfg.txt@", ":2", "abs-path"} {
		if !strings.Contains(reason, want) {
			t.Errorf("reason lacks %q: %s", want, reason)
		}
	}
	if strings.Contains(reason+err.Error(), "someone") {
		t.Errorf("matched text repeated: %s / %v", reason, err)
	}
}

// test:merge-head-moved-is-rechecked (D-740): the head that was checked is the
// one the merge request names; one that moved during the check is refused by
// GitHub and checked again.
func TestMergeHeadMovedIsRechecked(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	w := newWorld(t, map[string]string{"c.txt": "c\n"})
	check, moved := w.env.Gate, false
	w.env.Gate = func(ctx context.Context, reqID, head string) error {
		err := check(ctx, reqID, head)
		if !moved {
			moved = true
			w.outside(map[string]string{"cfg.txt": "dir: " + privatePath() + "\n"})
		}
		return err
	}
	if res, err := Run(ctx, w.env, w.req()); err != nil || res.Event != nil || len(w.gh.merges) != 0 {
		t.Fatalf("the head moved after its check: %+v err %v merges %v", res, err, w.gh.merges)
	}
	_, err := Run(ctx, w.env, w.req())
	if _, ok := model.ActionReason(err); !ok || len(w.gh.merges) != 0 {
		t.Fatalf("the new head was not checked: err %v merges %v", err, w.gh.merges)
	}
}

// test:merge-message-refused (D-740): the message is redacted by privguard's
// own rules too; one that cannot be sent merges nothing and names its line and
// kind, not the requirement's title.
func TestMergeMessageRefused(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	w := newWorld(t, map[string]string{"c.txt": "c\n"})
	w.env.CoAuthor = wsgit.Identity{Name: "someone", Email: privateMail()}
	w.env.Check = refusedAt{}
	_, err := Run(ctx, w.env, w.req())
	reason, ok := model.ActionReason(err)
	if !ok || len(w.gh.merges) != 0 {
		t.Fatalf("want a hand-off and no merge, got %v, merges %v", err, w.gh.merges)
	}
	for _, want := range []string{"合并提交信息", "第 3 行", "token", "session_git"} {
		if !strings.Contains(reason, want) {
			t.Errorf("reason lacks %q: %s", want, reason)
		}
	}
	if strings.Contains(reason, "标题与目标") {
		t.Errorf("the reason sends the reader to the wrong place: %s", reason)
	}

	w = newWorld(t, map[string]string{"c.txt": "c\n"})
	w.env.CoAuthor = wsgit.Identity{Name: "someone", Email: privateMail()}
	if _, err := Run(ctx, w.env, w.req()); err != nil || len(w.gh.merges) != 1 {
		t.Fatalf("redacted merge: err %v merges %v", err, w.gh.merges)
	}
	if msg := w.gh.merges[0]["commit_message"]; strings.Contains(msg, privateMail()) || !strings.Contains(msg, "Requirement r1") {
		t.Errorf("GitHub received %q", msg)
	}
}

// refusedAt is a checker whose second scanner matches line 3.
type refusedAt struct{}

func (refusedAt) Check(string) (privguard.Checked, int, error) {
	return privguard.Checked{}, 0, &privguard.Refusal{Findings: []privguard.Finding{{Rule: "gitleaks", Kind: "token", Line: 3}}}
}

// A header no scanner reads, on a head foreman did not push, merges nothing
// (D-740); the reason names the commit and the kind.
func TestMergeHeadHiddenHeader(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	w := newWorld(t, map[string]string{"c.txt": "c\n"})
	terms := filepath.Join(t.TempDir(), "terms.txt")
	testkit.WriteFile(t, terms, "fixtureownerword\n")
	w.integ.UsePushGuard(func(ctx context.Context, dir, base, head string) error { // the stops of the daemon's gate
		found, err := wsintegrate.GateStops(ctx, privguard.PushGate{TermsPath: terms}, nil, dir, base, head, "", wsintegrate.MergeCheck(ctx))
		if err == nil && len(found) > 0 {
			err = &privguard.Refusal{Findings: found}
		}
		return err
	})
	w.outside(map[string]string{"d.txt": "d\n"})
	w.run("fetch", "-q", w.remote, "foreman/r1")
	object, err := w.git.Run(ctx, w.work, "cat-file", "commit", "FETCH_HEAD")
	if err != nil {
		t.Fatal(err)
	}
	headers, message, _ := strings.Cut(object, "\n\n")
	file := filepath.Join(t.TempDir(), "commit")
	testkit.WriteFile(t, file, headers+"\nmergetag held here\n\n"+message+"\n")
	sha, err := w.git.Line(ctx, w.work, "hash-object", "-t", "commit", "-w", file)
	if err != nil {
		t.Fatal(err)
	}
	w.run("push", "-q", "-f", w.remote, sha+":refs/heads/foreman/r1")

	_, err = Run(ctx, w.env, w.req())
	reason, ok := model.ActionReason(err)
	if !ok || len(w.gh.merges) != 0 {
		t.Fatalf("want a hand-off and no merge, got %v, merges %v", err, w.gh.merges)
	}
	for _, want := range []string{"commit:" + sha[:8], "commit-header"} {
		if !strings.Contains(reason, want) {
			t.Errorf("reason lacks %q: %s", want, reason)
		}
	}
}

// test:external-commit-lost-never-merged (D-741): a remote branch that went back
// past foreman's head is not merged, even though that head passed CI before.
func TestExternalCommitLostNeverMerged(t *testing.T) {
	t.Parallel()
	w := newWorld(t, map[string]string{"c.txt": "c\n"})
	w.run("push", "-q", "--force", w.remote, "main:refs/heads/foreman/r1")
	_, err := Run(context.Background(), w.env, w.req())
	reason, ok := model.ActionReason(err)
	if !ok || !strings.Contains(reason, "foreman 之外被改动") || len(w.gh.merges) != 0 {
		t.Fatalf("want a hand-off and no merge, got %v, merges %v", err, w.gh.merges)
	}
}
