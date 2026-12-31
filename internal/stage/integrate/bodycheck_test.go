package integrate

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/spec/model"
	ctxmd "github.com/andrewrong/foreman/internal/stage/context"
	"github.com/andrewrong/privguard"
)

// withBodyCheck wires a test runner to the world's integration directory: the
// command runs in a throwaway checkout of head with the default branch as
// origin/<default>, body on stdin and in a file, like the sandboxed runner in
// stage/check (which stage/integrate may not import, MD-11).
func (w *world) withBodyCheck() {
	w.env.BodyCheck = func(ctx context.Context, argv []string, head, body string) (ctxmd.BodyCheckResult, error) {
		dir := filepath.Join(w.t.TempDir(), "work")
		if err := w.integ.ExportWithBase(ctx, head, dir); err != nil {
			return ctxmd.BodyCheckResult{}, err
		}
		file := filepath.Join(filepath.Dir(dir), "pr-body.md")
		if err := os.WriteFile(file, []byte(body), 0o600); err != nil {
			return ctxmd.BodyCheckResult{}, err
		}
		var st ctxmd.BodyStreams // the production writer: exec copies the streams from two goroutines
		cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
		cmd.Dir, cmd.Stdin, cmd.Stdout, cmd.Stderr = dir, strings.NewReader(body), st.StdoutWriter(), st.StderrWriter()
		cmd.Env = append(os.Environ(), "FOREMAN_PR_BODY_FILE="+file, "FOREMAN_PR_HEAD="+head, "FOREMAN_PR_BASE="+w.integ.Default)
		err := cmd.Run()
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			return ctxmd.BodyCheckResult{Code: ee.ExitCode(), Output: st.Combined(), Stdout: st.StdoutOnly()}, nil
		}
		if err != nil {
			return ctxmd.BodyCheckResult{}, err
		}
		return ctxmd.BodyCheckResult{Passed: true, Output: st.Combined(), Stdout: st.StdoutOnly()}, nil
	}
}

func (w *world) created() bool {
	for _, r := range w.gh.requests {
		if r == "POST /repos/acme/widgets/pulls" || strings.HasPrefix(r, "PATCH ") {
			return true
		}
	}
	return false
}

// script is a real command: it needs the body on stdin and in the file, the
// requirement's checkout as the working directory (b.txt came from the step),
// and the default branch as the base ref.
const bodyCheckScript = `body=$(cat) || exit 2
[ "$body" = "$(cat "$FOREMAN_PR_BODY_FILE")" ] || { echo "stdin and file differ"; exit 2; }
[ -f b.txt ] || { echo "not the requirement checkout"; exit 2; }
git rev-parse --verify --quiet origin/$FOREMAN_PR_BASE >/dev/null || { echo "no base ref"; exit 2; }
case "$body" in *"$WANT"*) ;; *) echo "Contracts line mismatch: want $WANT"; exit 1;; esac`

func (w *world) checkReq(want string) Request {
	req := w.bodyReq()
	req.BodyCheck = []string{"/bin/sh", "-c", strings.ReplaceAll(bodyCheckScript, "$WANT", want)}
	return req
}

// test:pr-body-check-passes-and-opens (D-165): a body the project's command
// accepts goes out as before; the command saw the body and the head's checkout.
func TestPrBodyCheckPassesAndOpens(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.withBodyCheck()
	res, err := Run(context.Background(), w.env, w.checkReq("Contracts: unchanged"))
	if err != nil || res.Event != nil || res.PR != 7 || !strings.Contains(w.gh.createdBody, "Contracts: unchanged") {
		t.Fatalf("run: %+v err %v body %q", res, err, w.gh.createdBody)
	}
}

// test:pr-body-check-failure-holds (D-165): a body the command rejects sends
// nothing and is not an l1_fail (that would dispatch the coder): the Run
// returns a needs-action error whose Chinese reason carries the command output.
// An open PR is left as it is.
func TestPrBodyCheckFailureHolds(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.withBodyCheck()
	ctx := context.Background()
	res, err := Run(ctx, w.env, w.checkReq("Contracts: held v1 retired"))
	reason, ok := model.ActionReason(err)
	if !ok || res.Event != nil || w.created() {
		t.Fatalf("want a hold and nothing sent: %+v err %v created %v", res, err, w.created())
	}
	for _, want := range []string{"pr.body_check", "退出码 1", "Contracts line mismatch: want Contracts: held v1 retired", "不会交给模型"} {
		if !strings.Contains(reason, want) {
			t.Errorf("notice lacks %q:\n%s", want, reason)
		}
	}

	// An open PR with an older body: the new body is rejected, nothing is patched.
	if _, err := Run(ctx, w.env, w.bodyReq()); err != nil {
		t.Fatal(err)
	}
	w.stepWithTrailer("S2", "c.txt", "retire\n\nPR-Body: Contracts: held v1 retired")
	req := w.checkReq("Contracts: unchanged")
	req.PR = 7
	res, err = Run(ctx, w.env, req)
	if _, ok := model.ActionReason(err); !ok || res.Event != nil || strings.Contains(w.gh.pr.Body, "held v1") {
		t.Fatalf("an updated body that fails must hold: %+v err %v body %q", res, err, w.gh.pr.Body)
	}
}

// test:pr-body-check-unrunnable-holds (D-165): a command that cannot start is
// the environment, not the body: it holds with its own wording.
func TestPrBodyCheckUnrunnableHolds(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.withBodyCheck()
	req := w.bodyReq()
	req.BodyCheck = []string{filepath.Join(w.root, "no-such-command")}
	res, err := Run(context.Background(), w.env, req)
	reason, ok := model.ActionReason(err)
	if !ok || res.Event != nil || w.created() || !strings.Contains(reason, "无法运行") {
		t.Fatalf("want a hold about the command: %+v err %v reason %q", res, err, reason)
	}
}

// test:pr-body-check-unset-unchanged (D-165): without pr.body_check nothing
// runs, whatever the Env carries.
func TestPrBodyCheckUnsetUnchanged(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.env.BodyCheck = func(context.Context, []string, string, string) (ctxmd.BodyCheckResult, error) {
		t.Error("the body check ran although none is configured")
		return ctxmd.BodyCheckResult{}, nil
	}
	res, err := Run(context.Background(), w.env, w.bodyReq())
	if err != nil || res.Event != nil || res.PR != 7 || !w.created() {
		t.Fatalf("run: %+v err %v", res, err)
	}
}

// checkerFunc fails the texts it returns an error for.
type checkerFunc func(string) error

func (f checkerFunc) Check(text string) (privguard.Checked, int, error) {
	if err := f(text); err != nil {
		return privguard.Checked{}, 0, err
	}
	return privguard.SecretsChecker{}.Check(text)
}

// Only a finding in the title or body hands off; a scanner that cannot run is
// retried. Neither sends anything (D-708).
func TestPrTextFindingOrTrouble(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	req := w.bodyReq()
	for name, c := range map[string]struct {
		err   error
		holds bool
	}{"finding": {&privguard.Refusal{}, true}, "trouble": {errors.New("scanner cannot run"), false}} {
		for _, part := range []string{"body", "title"} {
			w.env.Check = checkerFunc(func(text string) error {
				if (text == req.Title) == (part == "title") {
					return c.err
				}
				return nil
			})
			_, err := Run(context.Background(), w.env, req)
			if _, ok := model.ActionReason(err); err == nil || ok != c.holds || w.created() {
				t.Errorf("%s %s: err %v created %v", name, part, err, w.created())
			}
		}
	}
}
