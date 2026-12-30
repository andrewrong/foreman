package integrate

import (
	"bytes"
	"context"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/spec/model"
	ctxmd "github.com/andrewrong/foreman/internal/stage/context"
)

// deriveScript derives the Contracts line from the diff against the base
// branch, like the project's scripts/contracts does: c.txt in the diff means
// the contract changed.
const deriveScript = `if git diff --name-only origin/$FOREMAN_PR_BASE HEAD | grep -q '^c.txt$'; then echo "Contracts: changed"; else echo "Contracts: unchanged"; fi`

func (w *world) deriveReq() Request {
	req := w.bodyReq()
	req.BodyDerive = []string{"/bin/sh", "-c", deriveScript}
	return req
}

// test:pr-body-derive-replaces-coder-line (D-258): the coder says "additive"
// but the diff says the contract changed: the PR body carries the line the
// command derived from the diff, for a new PR and for an open PR whose body is
// updated; the dropped coder line is logged.
func TestPrBodyDeriveReplacesCoderLine(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.withBodyCheck()
	var logs bytes.Buffer
	w.env.Log = slog.New(slog.NewTextHandler(&logs, nil))
	ctx := context.Background()
	w.stepWithTrailer("S2", "c.txt", "retire\n\nPR-Body: Contracts: obs.fx_rate r1 additive\nPR-Body: Docs: updated")

	res, err := Run(ctx, w.env, w.deriveReq())
	if err != nil || res.Event != nil || res.PR != 7 {
		t.Fatalf("run: %+v err %v", res, err)
	}
	want := "Retire a contract.\n\nContracts: changed\nCloses #1\nDocs: updated\n"
	if w.gh.createdBody != want {
		t.Errorf("PR body = %q, want %q", w.gh.createdBody, want)
	}
	if got := logs.String(); !strings.Contains(got, "obs.fx_rate r1 additive") || !strings.Contains(got, "Contracts: changed") {
		t.Errorf("the dropped coder line and its replacement must be logged: %s", got)
	}

	// An open PR: a later commit with a wrong line is replaced in the update.
	w.stepWithTrailer("S3", "d.txt", "more\n\nPR-Body: Contracts: held v2 additive")
	req := w.deriveReq()
	req.PR = 7
	if res, err := Run(ctx, w.env, req); err != nil || res.Event != nil {
		t.Fatalf("update: %+v err %v", res, err)
	}
	if !strings.Contains(w.gh.pr.Body, "Contracts: changed") || strings.Contains(w.gh.pr.Body, "additive") {
		t.Errorf("open PR body keeps the coder's line: %q", w.gh.pr.Body)
	}
}

// test:pr-body-derive-unset-unchanged (D-258): without pr.body_derive the
// coder's line goes out as before and nothing runs.
func TestPrBodyDeriveUnsetUnchanged(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.env.BodyCheck = func(context.Context, []string, string, string) (ctxmd.BodyCheckResult, error) {
		t.Error("a command ran although neither pr.body_derive nor pr.body_check is configured")
		return ctxmd.BodyCheckResult{}, nil
	}
	w.stepWithTrailer("S2", "c.txt", "retire\n\nPR-Body: Contracts: obs.fx_rate r1 additive")
	res, err := Run(context.Background(), w.env, w.bodyReq())
	want := "Retire a contract.\n\nContracts: obs.fx_rate r1 additive\nCloses #1\n"
	if err != nil || res.Event != nil || w.gh.createdBody != want {
		t.Fatalf("run: %+v err %v body %q", res, err, w.gh.createdBody)
	}
}

// test:pr-body-derive-failure-holds (D-258): a derive command that fails or
// cannot run holds the requirement for the owner (needs_action) and sends no
// PR text; the coder's unchecked line is never sent as a fallback.
func TestPrBodyDeriveFailureHolds(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.withBodyCheck()
	w.stepWithTrailer("S2", "c.txt", "retire\n\nPR-Body: Contracts: obs.fx_rate r1 additive")
	for name, argv := range map[string][]string{
		"exit 3":     {"/bin/sh", "-c", "echo boom >&2; exit 3"},
		"unrunnable": {filepath.Join(w.root, "no-such-command")},
	} {
		req := w.bodyReq()
		req.BodyDerive = argv
		res, err := Run(context.Background(), w.env, req)
		reason, ok := model.ActionReason(err)
		if !ok || res.Event != nil || w.created() || !strings.Contains(reason, "pr.body_derive") {
			t.Fatalf("%s: want a hold naming pr.body_derive and nothing sent: %+v err %v created %v reason %q", name, res, err, w.created(), reason)
		}
		if name == "exit 3" && (!strings.Contains(reason, "boom") || !strings.Contains(reason, "退出码 3")) {
			t.Errorf("notice lacks exit code and output: %s", reason)
		}
	}
}

// test:pr-body-derive-cached-per-head (D-258): the command runs once per head
// and command, not on every poll.
func TestPrBodyDeriveCachedPerHead(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.withBodyCheck()
	inner, runs := w.env.BodyCheck, 0
	w.env.BodyCheck = func(ctx context.Context, argv []string, head, body string) (ctxmd.BodyCheckResult, error) {
		runs++
		return inner(ctx, argv, head, body)
	}
	w.env.Derived = &DeriveCache{}
	ctx := context.Background()
	if _, err := Run(ctx, w.env, w.deriveReq()); err != nil {
		t.Fatal(err)
	}
	req := w.deriveReq()
	req.PR = 7
	if _, err := Run(ctx, w.env, req); err != nil || runs != 1 {
		t.Fatalf("err %v, derive ran %d times for one head, want 1", err, runs)
	}
	w.stepWithTrailer("S2", "c.txt", "retire")
	if _, err := Run(ctx, w.env, req); err != nil || runs != 2 {
		t.Fatalf("err %v, a new head must run it again: %d runs", err, runs)
	}
}

// test:pr-body-derive-applies-lines (D-258): a derived line replaces commit
// lines of its prefix, other lines are kept, blank lines are skipped, and what
// was dropped is reported.
func TestPrBodyDeriveAppliesLines(t *testing.T) {
	t.Parallel()
	kept, dropped := ApplyDerived([]string{"Contracts: a additive", "Docs: x", "Contracts: changed"}, []string{"Contracts: changed", "", "  Tests: n/a  "})
	if strings.Join(kept, "|") != "Docs: x|Contracts: changed|Tests: n/a" || strings.Join(dropped, "|") != "Contracts: a additive" {
		t.Errorf("kept %q dropped %q", kept, dropped)
	}
}
