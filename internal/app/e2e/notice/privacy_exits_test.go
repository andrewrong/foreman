package notice

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/app"
	. "github.com/andrewrong/foreman/internal/app/e2e/kit"
	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/harness/api"
	"github.com/andrewrong/foreman/internal/pipeline/state"
	"github.com/andrewrong/foreman/internal/spec/model"
	"github.com/andrewrong/foreman/internal/testkit"
	"github.com/andrewrong/foreman/internal/workspace/leaks"
	"github.com/andrewrong/privguard"
)

// exitWord is a made-up word the tests put on the owner's list.
const exitWord = "zorptag"

// switchedScanner is the pinned gitleaks behind a script whose behaviour the
// test switches: off (it cannot start) or junk (text scans report garbage).
type switchedScanner struct{ dir, bin string }

func newSwitchedScanner(t *testing.T) switchedScanner {
	t.Helper()
	bin, err := leaks.Binary(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	s := switchedScanner{dir: t.TempDir(), bin: bin}
	s.set(t, "ok")
	return s
}

func (s switchedScanner) path() string { return filepath.Join(s.dir, "gitleaks") }

func (s switchedScanner) set(t *testing.T, mode string) {
	t.Helper()
	// junk answers a scan of pull request or merge text (its first argument is
	// the flag Scanner.Text adds) with a report nothing can parse.
	script := "#!/bin/sh\n"
	if mode == "junk" {
		script += `if [ "$1" = --ignore-gitleaks-allow ]; then
  prev=; for a in "$@"; do [ "$prev" = --report-path ] && echo junk > "$a"; prev=$a; done; exit 0
fi
`
	}
	script += fmt.Sprintf("exec '%s' \"$@\"\n", s.bin)
	testkit.WriteFileMode(t, s.path(), script, 0o755)
	perm := os.FileMode(0o755)
	if mode == "off" {
		perm = 0o600
	}
	if err := os.Chmod(s.path(), perm); err != nil {
		t.Fatal(err)
	}
}

func holdText(t *testing.T, a *app.App) string {
	t.Helper()
	var out []string
	if err := a.Stores.Work.Read(context.Background(), func(tx *sql.Tx) error {
		rows, err := tx.Query(`SELECT what FROM asks WHERE req_id = ? AND status = 'open'`, ReqID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var s string
			if err := rows.Scan(&s); err != nil {
				return err
			}
			out = append(out, s)
		}
		return rows.Err()
	}); err != nil {
		t.Fatal(err)
	}
	return strings.Join(out, "\n")
}

func tickOnce(t *testing.T, a *app.App, clk *clock.Fake) {
	t.Helper()
	if err := BpTick(t, a, clk, true); err != nil {
		t.Logf("tick: %v", err)
	}
}

// test:privacy-gate-at-every-github-exit (D-738): one requirement through the
// composed daemon with the real word lists and gitleaks, against what the fake
// GitHub and the bare remote actually receive at each exit.
func TestPrivacyGateAtEveryGithubExit(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	scanner := newSwitchedScanner(t)
	q := NewScriptQueue(t)
	q.Push(api.RoleCoder, CoderCommits("implement Sum", OkFiles()))
	q.Push(api.RoleReviewer, ReviewerSays("approve", "sum.go", 3))
	f := NewFixture(t)
	clk := clock.NewFake(time.Unix(1_800_000_000, 0))
	gh, ghURL := NewFakeGitHub(t, func(branch string) string { return f.RemoteSHA("refs/heads/" + branch) })
	cfg := f.Config(clk, ghURL, nil)
	cfg.ScriptFor, cfg.SessionMaxTurns = q.Pick, 50
	cfg.Leaks = leaks.Scanner{Argv: []string{scanner.path()}}
	a, err := app.Compose(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close() })
	// The title holds a listed word (replaced, D-126 2); the goal holds a
	// credential only gitleaks knows (refused, D-708 2).
	title := "add Sum for " + exitWord
	secret, secretLine := testkit.FakeSecret()
	if err := state.InsertRequirement(ctx, a.Stores.Work, model.Requirement{ID: ReqID, Kind: model.KindFeature, Source: model.SourceOwner,
		Priority: model.P2, Flow: model.FlowBlueprint, SpecVersion: 1, Branch: "foreman/" + ReqID, Hold: model.HoldNone,
		Status: model.StatusSubmitted, Size: model.SizeS,
		Spec: model.Spec{Title: title, Goal: "Sum adds two ints\n" + secretLine, Change: []string{"sum.go"},
			Outcome: []model.Acceptance{{ID: "A1", EARS: "When Sum(1,2) is called the system shall return 3",
				Verify: model.VerifyTest, VerifyDetail: "go test ./...", SandboxOK: true}}}}); err != nil {
		t.Fatal(err)
	}
	list := app.TermsPath(cfg.Home)
	listed := "fixtureownerword\n" + exitWord + "\n"
	writeList(t, list, listed)
	remoteHas := func() bool { return strings.Contains(testkit.Git(t, f.Remote, "for-each-ref"), "foreman/"+ReqID) }
	state := func() (s string) {
		Query(t, a, `SELECT COALESCE(json_extract(bp, '$.state'), '') FROM requirements WHERE id = '`+ReqID+`'`, &s)
		return s
	}
	DriveBlueprint(t, a, clk, 120, "ci_wait")

	// The push with a scanner that cannot start: nothing leaves, and nobody is
	// asked to fix a GitHub refusal that never happened.
	scanner.set(t, "off")
	for range 2 {
		tickOnce(t, a, clk)
	}
	if remoteHas() || len(gh.Created) != 0 || state() == "handed_off" {
		t.Fatalf("scanner off: pushed %v, PRs %v, state %s, asked %q", remoteHas(), gh.Created, state(), holdText(t, a))
	}
	// A report nothing can parse for the title and body: pushed, no pull request.
	scanner.set(t, "junk")
	for range 120 {
		if remoteHas() {
			break
		}
		tickOnce(t, a, clk)
	}
	if !remoteHas() || len(gh.Created) != 0 || state() == "handed_off" {
		t.Fatalf("junk report: pushed %v, PRs %v, state %s, asked %q", remoteHas(), gh.Created, state(), holdText(t, a))
	}
	// A credential in the goal: no pull request, the owner is asked.
	scanner.set(t, "ok")
	DriveBlueprint(t, a, clk, 120, "handed_off")
	if why := holdText(t, a); !strings.Contains(why, "正文第 2 行") || strings.Contains(why, secret) {
		t.Errorf("body finding asked %q", why)
	}
	if len(gh.Created) != 0 || len(gh.Comments) != 0 || len(gh.Merges) != 0 {
		t.Fatalf("body finding sent: created %v, comments %v, merges %v", gh.Created, gh.Comments, gh.Merges)
	}

	// The goal fixed: the pull request goes out, the listed word replaced.
	SqlExec(t, a, `UPDATE requirements SET spec = json_set(spec, '$.goal', 'Sum adds two ints') WHERE id = ?`, ReqID)
	gh.Set(func() { gh.Pending = true })
	q.Push(api.RoleCoder, CoderCommits("note the change", map[string]string{"notes.txt": "done\n"}))
	q.Push(api.RoleReviewer, ReviewerSays("approve", "sum.go", 3))
	if _, err := a.Resume(ctx, ReqID, ""); err != nil {
		t.Fatal(err)
	}
	DriveBlueprint(t, a, clk, 120, "ci_wait")
	for range 120 {
		if len(gh.Created) > 0 {
			break
		}
		tickOnce(t, a, clk)
	}
	if len(gh.Created) != 1 || !strings.Contains(gh.Created[0].Body, "Sum adds two ints") || gh.Created[0].Title == "" ||
		strings.Contains(gh.Created[0].Title+gh.Created[0].Body, exitWord) || strings.Contains(gh.Created[0].Body, secret) {
		t.Fatalf("pull request: %+v", gh.Created)
	}

	// The merge message is checked when it is sent, against the list of that
	// moment: a word listed after the pull request went out is replaced too.
	gh.Set(func() { gh.Pending = false })
	DriveBlueprint(t, a, clk, 120, "merging")
	// D-740: a commit someone else pushes to the pull request is checked before
	// the merge: refused, nothing is merged; the word gone, it goes.
	outside := t.TempDir()
	testkit.Git(t, outside, "clone", "-q", "-b", "foreman/"+ReqID, f.Remote, ".")
	testkit.WriteFile(t, filepath.Join(outside, "outside.txt"), "one\nfor quxmarker\n")
	testkit.Git(t, outside, "add", "-A")
	testkit.Git(t, outside, "commit", "-q", "-m", "by hand")
	testkit.Git(t, outside, "push", "-q")
	writeList(t, list, listed+"quxmarker\n")
	DriveBlueprint(t, a, clk, 120, "handed_off")
	if why := holdText(t, a); len(gh.Merges) != 0 || !strings.Contains(why, "outside.txt@") || !strings.Contains(why, ":2") || strings.Contains(why, "quxmarker") {
		t.Fatalf("merges %v, asked %q", gh.Merges, why)
	}
	writeList(t, list, listed+"co-authored\n")
	q.Push(api.RoleCoder, CoderCommits("go on", map[string]string{"more.txt": "more\n"}))
	q.Push(api.RoleReviewer, ReviewerSays("approve", "sum.go", 3))
	if _, err := a.Resume(ctx, ReqID, ""); err != nil {
		t.Fatal(err)
	}
	DriveBlueprint(t, a, clk, 120, "merging")
	head := f.RemoteSHA("refs/heads/foreman/" + ReqID)
	DriveBlueprint(t, a, clk, 120, "done")
	if len(gh.Merges) != 1 || gh.Merges[0]["sha"] != head {
		t.Fatalf("merge request %v, want one on %s", gh.Merges, head)
	}
	if msg := gh.Merges[0]["commit_message"]; !strings.Contains(msg, "Requirement "+ReqID) || strings.Contains(strings.ToLower(msg), "co-authored") {
		t.Errorf("merge message %q, want the listed line replaced and the rest kept", msg)
	}
}

// test:privacy-push-message-refused (D-738): a commit message is public too; a
// listed word in it stops the push, and the report names no word.
func TestPrivacyPushMessageRefused(t *testing.T) {
	t.Parallel()
	a, home := composeScripted(t)
	writeList(t, app.TermsPath(home), exitWord+"\n")
	git := func(args ...string) {
		t.Helper()
		args = append([]string{"-C", a.Integ.Path, "-c", "user.name=foreman", "-c", "user.email=foreman@users.noreply.example"}, args...)
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	git("checkout", "--quiet", "--force", "-B", "foreman/r1", a.Integ.Default)
	git("commit", "--quiet", "--allow-empty", "-m", "sum for "+exitWord)
	err := a.Integ.Push(context.Background(), "r1")
	var refused *privguard.Refusal
	if !errors.As(err, &refused) {
		t.Fatalf("push: %v", err)
	}
	report := leaks.Report(refused, "push")
	if strings.Contains(report, exitWord) || !strings.Contains(report, "message") {
		t.Errorf("report %q", report)
	}
	if out, _ := exec.Command("git", "-C", a.Integ.Path, "ls-remote", "--heads", "origin", "foreman/r1").Output(); len(out) != 0 {
		t.Errorf("pushed: %s", out)
	}
}

// test:push-branch-name-gate (D-740): a requirement id holding a listed word or
// what a built-in rule knows is not pushed as a branch name; the owner is
// asked, and the reason repeats neither.
func TestPushBranchNameGate(t *testing.T) {
	t.Parallel()
	a, home := composeScripted(t)
	writeList(t, app.TermsPath(home), exitWord+"\n")
	for id, ok := range map[string]bool{"R-" + exitWord + "-1": false, "R-10.20." + "30.40-1": false, "R-p-1": true} {
		testkit.Git(t, a.Integ.Path, "branch", "-f", "foreman/"+id, "refs/remotes/mirror/"+a.Integ.Default)
		err := a.Integ.Push(context.Background(), id)
		sent := testkit.Git(t, a.Integ.Path, "ls-remote", "--heads", "origin", "foreman/"+id) != ""
		reason, human := model.ActionReason(err)
		if sent != ok || human == ok {
			t.Errorf("%s: on the remote %v, err %v", id, sent, err)
		}
		if !ok && (!strings.Contains(reason, "分支名") || strings.Contains(reason+err.Error(), exitWord) || strings.Contains(reason, "30.40")) {
			t.Errorf("%s: reason %q err %v", id, reason, err)
		}
	}
}
