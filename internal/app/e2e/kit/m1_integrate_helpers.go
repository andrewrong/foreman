package kit

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"testing"
	"time"

	"go.yaml.in/yaml/v3"

	"github.com/andrewrong/foreman/internal/harness/scripted"
	"github.com/andrewrong/foreman/internal/pipeline/state"
	"github.com/andrewrong/foreman/internal/spec/model"
)

// repoRoot is the repository root, found from this source file so that the
// test packages below internal/app/e2e do not depend on their depth.
func repoRoot() string {
	_, file, _, _ := runtime.Caller(0)
	return filepath.Join(filepath.Dir(file), "..", "..", "..", "..")
}

// RepoGuardrails reads the base list of the repository's own
// spec/guardrails.yaml (the daemon's config module will do this; the test
// project is treated as foreman itself, so the foreman-scoped globs apply).
func RepoGuardrails(t *testing.T) []model.Guardrail {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(repoRoot(), "spec", "guardrails.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Base []struct{ ID, Glob string } `yaml:"base"`
	}
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	var out []model.Guardrail
	for _, g := range doc.Base {
		out = append(out, model.Guardrail{ID: g.ID, Glob: g.Glob})
	}
	if len(out) == 0 {
		t.Fatal("no guardrails in spec/guardrails.yaml")
	}
	return out
}

// CoderFor is a coder script that commits files and reports the acceptance
// ids it was given (a fix step's are finding ids, not A1).
func CoderFor(msg string, files map[string]string, ids ...string) scripted.Script {
	names := make([]string, 0, len(files))
	for n := range files {
		names = append(names, n)
	}
	sort.Strings(names)
	var acts []scripted.Action
	for _, n := range names {
		acts = append(acts, scripted.Action{Write: &scripted.Write{Path: n, Content: files[n]}})
	}
	var acc []string
	for _, id := range ids {
		acc = append(acc, fmt.Sprintf(`{"id":%q,"result":"pass","evidence":"go test"}`, id))
	}
	acts = append(acts,
		scripted.Action{Git: []string{"add", "-A"}},
		scripted.Action{Git: []string{"commit", "-q", "-m", msg}},
		scripted.Action{Write: &scripted.Write{Path: "$RUN_DIR/result.json", Content: `{"schema_version":1,"run_id":"{{RUN_ID}}","role":"coder","status":"ok","commits":["{{HEAD}}"],"acceptance":[` +
			strings.Join(acc, ",") + `]}`}},
		scripted.Action{Finish: &scripted.Finish{Turns: 2, Input: 100, Output: 20, Text: "done"}})
	return scripted.Script{Actions: acts}
}

// Pr reads a column of the requirement's E-PR row.
func (s *Scenario) Pr(col string) string {
	s.T.Helper()
	var v string
	Query(s.T, s.App, fmt.Sprintf(`SELECT COALESCE(%s, '') FROM pull_requests WHERE req_id = '%s'`, col, ReqID), &v)
	return v
}

func (s *Scenario) ReqCounter(name string) int {
	s.T.Helper()
	var raw string
	Query(s.T, s.App, fmt.Sprintf(`SELECT req_counters FROM requirements WHERE id = '%s'`, ReqID), &raw)
	m := map[string]int{}
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		s.T.Fatal(err)
	}
	return m[name]
}

func (s *Scenario) Hold() string {
	s.T.Helper()
	var h string
	Query(s.T, s.App, fmt.Sprintf(`SELECT hold FROM requirements WHERE id = '%s'`, ReqID), &h)
	return h
}

// OpenAsks lists "<h item> <subject>" of the open asks.
func (s *Scenario) OpenAsks() []string {
	s.T.Helper()
	var out []string
	err := s.App.Stores.Work.Read(context.Background(), func(tx *sql.Tx) error {
		rows, err := tx.Query(`SELECT h_item, subject FROM asks WHERE status = 'open' ORDER BY id`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var h, subj string
			if err := rows.Scan(&h, &subj); err != nil {
				return err
			}
			out = append(out, h+" "+subj)
		}
		return rows.Err()
	})
	if err != nil {
		s.T.Fatal(err)
	}
	return out
}

// DeadlineOf is the step's deadline (zero when none).
func (s *Scenario) DeadlineOf(id string) time.Time {
	s.T.Helper()
	var d string
	Query(s.T, s.App, fmt.Sprintf(`SELECT COALESCE(deadline, '') FROM steps WHERE id = '%s'`, id), &d)
	if d == "" {
		return time.Time{}
	}
	at, err := time.Parse("2006-01-02T15:04:05.000000000Z07:00", d)
	if err != nil {
		s.T.Fatal(err)
	}
	return at
}

// OwnerAnswers is the owner's answer to the open ask (H21 and the other table
// B rows), as the notify transport will deliver it.
func (s *Scenario) OwnerAnswers(answer string) state.ReqOutcome {
	s.T.Helper()
	out, err := s.App.Engine.TransitionReq(context.Background(), s.App.Stores.Work, ReqID, state.Event{Name: "owner_answer", Answer: answer})
	if err != nil {
		s.T.Fatal(err)
	}
	s.Rows = append(s.Rows, out.RowID)
	s.T.Logf("owner_answer %s -> RowID %s", answer, out.RowID)
	return out
}

// AtStep ticks until the step reaches the state/stage/reason.
func (s *Scenario) AtStep(id, st, stage, reason string, max int) {
	s.T.Helper()
	s.Until(max, fmt.Sprintf("%s at %s/%s/%s", id, st, stage, reason), func() bool {
		a, b, c := s.StepPos(id)
		return a == st && b == stage && c == reason
	})
}

// RemoteHead is the tip of the requirement branch on the remote.
func (s *Scenario) RemoteHead() string { return s.F.RemoteSHA("refs/heads/foreman/" + ReqID) }

// PushMain commits files to the remote's default branch, as the owner or
// another requirement's merge would (base movement for update-branch).
func (f *Fixture) PushMain(files map[string]string, msg string) {
	f.T.Helper()
	ctx := context.Background()
	for name, body := range files {
		p := filepath.Join(f.Work, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			f.T.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			f.T.Fatal(err)
		}
	}
	f.Must(f.Git.Run(ctx, f.Work, "add", "-A"))
	f.Must(f.Git.Run(ctx, f.Work, "commit", "-q", "-m", msg))
	f.Must(f.Git.Run(ctx, f.Work, "push", "-q", f.Remote, "HEAD:refs/heads/"+f.TargetName()))
}

// TargetName is the branch the project's PRs are based on: Target, else main.
func (f *Fixture) TargetName() string {
	if f.Target == "" {
		return "main"
	}
	return f.Target
}

// DivergeTarget makes name the project's target branch (D-205) and lets it
// differ from the default branch: name is seed + release.txt, main is seed +
// main-only.txt, and the work tree is left on name, so PushMain pushes there.
func (f *Fixture) DivergeTarget(name string) {
	f.T.Helper()
	ctx := context.Background()
	commit := func(file, msg string) {
		if err := os.WriteFile(filepath.Join(f.Work, file), []byte(msg+"\n"), 0o600); err != nil {
			f.T.Fatal(err)
		}
		f.Must(f.Git.Run(ctx, f.Work, "add", "-A"))
		f.Must(f.Git.Run(ctx, f.Work, "commit", "-q", "-m", msg))
	}
	f.Must(f.Git.Run(ctx, f.Work, "checkout", "-q", "-b", name))
	commit("release.txt", "target only")
	f.Must(f.Git.Run(ctx, f.Work, "push", "-q", f.Remote, "HEAD:refs/heads/"+name))
	f.Must(f.Git.Run(ctx, f.Work, "checkout", "-q", "main"))
	commit("main-only.txt", "default only")
	f.Must(f.Git.Run(ctx, f.Work, "push", "-q", f.Remote, "HEAD:refs/heads/main"))
	f.Must(f.Git.Run(ctx, f.Work, "checkout", "-q", name))
	f.Target = name
}

// GithubUpdateBranch is what GitHub's update-branch does, done for real in the
// local bare remote: a merge commit of the default branch into the PR branch.
// A conflicting merge is an error (GitHub answers 422).
func (f *Fixture) GithubUpdateBranch(branch string) error {
	ctx := context.Background()
	head, err := f.Git.Line(ctx, f.Remote, "rev-parse", "refs/heads/"+branch)
	if err != nil {
		return err
	}
	main, err := f.Git.Line(ctx, f.Remote, "rev-parse", "refs/heads/"+f.TargetName())
	if err != nil {
		return err
	}
	out, err := f.Git.Run(ctx, f.Remote, "merge-tree", "--write-tree", "--no-messages", head, main)
	if err != nil {
		return err
	}
	tree, _, _ := strings.Cut(strings.TrimSpace(out), "\n")
	merge, err := f.Git.Line(ctx, f.Remote, "commit-tree", tree, "-p", head, "-p", main, "-m", "Merge branch '"+f.TargetName()+"' into "+branch)
	if err != nil {
		return err
	}
	_, err = f.Git.Run(ctx, f.Remote, "update-ref", "refs/heads/"+branch, merge, head)
	return err
}
