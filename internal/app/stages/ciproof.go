package stages

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"

	"github.com/andrewrong/foreman/internal/forge/ops"
	"github.com/andrewrong/foreman/internal/resource/gate"
	"github.com/andrewrong/foreman/internal/spec/suite"
	stagecheck "github.com/andrewrong/foreman/internal/stage/check"
)

// suiteNeed is what a requirement left to CI; Revoked says why that no longer
// holds, and then nothing of the requirement is left to CI again.
type suiteNeed struct {
	Revoked string       `json:"revoked,omitempty"`
	Claims  []suiteClaim `json:"claims,omitempty"`
}

type suiteClaim struct {
	Dir  string   `json:"dir"`
	Argv []string `json:"argv"`
	Jobs []string `json:"jobs"`
}

func (s *SuiteRuns) needKey(req string) string {
	return "suiteneed/" + s.project + "/" + strings.TrimPrefix(req, "foreman/")
}

func (s *SuiteRuns) need(ctx context.Context, req string) (n suiteNeed, err error) {
	var raw string
	err = s.db.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT value FROM meta WHERE key = ?`, s.needKey(req)).Scan(&raw)
	})
	if err == nil {
		err = json.Unmarshal([]byte(raw), &n)
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return n, fmt.Errorf("suite: CI jobs of %s: %w", req, err)
	}
	return n, nil
}

func (s *SuiteRuns) saveNeed(ctx context.Context, req string, n suiteNeed) error {
	raw, _ := json.Marshal(n)
	return s.db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO meta (key, value) VALUES (?, ?) ON CONFLICT (key) DO UPDATE SET value = excluded.value`, s.needKey(req), string(raw))
		return err
	})
}

// proofInput is what a proof of the change from its base to head reads besides
// the workflows; base "" is no change, as in a health check.
func (s *SuiteRuns) proofInput(ctx context.Context, base, head string) (files, changed []string, at suite.Versions, err error) {
	if files, err = s.Integ.FilesAt(ctx, head); err != nil || base == "" {
		return files, nil, nil, err
	}
	if changed, err = s.Integ.PRFiles(ctx, head); err != nil {
		return nil, nil, nil, err
	}
	from, err := s.Integ.MergeBase(ctx, head)
	if err != nil {
		return nil, nil, nil, err
	}
	return files, changed, func(file string) (string, string) {
		// A file that cannot be read is "": scripts that cannot be compared prove nothing.
		before, _, _ := s.Integ.FileAt(ctx, from, file)
		after, _, _ := s.Integ.FileAt(ctx, head, file)
		return before, after
	}, nil
}

// prover reads workflows with the project's [[ci]] rows; a change to the
// workflows themselves proves nothing.
func (s *SuiteRuns) prover(workflows map[string]string, changed []string) suite.CI {
	if slices.ContainsFunc(changed, func(f string) bool { return strings.HasPrefix(f, ".github/") }) {
		workflows = nil
	}
	var rows []suite.Row
	if s.Rows != nil {
		for _, r := range s.Rows() {
			rows = append(rows, suite.Row{Workflow: r.Workflow, Job: r.Job, Step: r.Step, Argv: [][]string{r.SameAs, r.L0}})
		}
	}
	return suite.Prove(workflows, rows...)
}

// Cover is suite.Runs: the CI jobs of the default branch that run the suite of
// c, recorded for its requirement so that integrate and merge require them.
func (s *SuiteRuns) Cover(ctx context.Context, c suite.Claim) ([]string, string, error) {
	if s.Mirror == nil || s.Integ == nil {
		return nil, "", nil
	}
	var n suiteNeed
	var err error
	if c.Req != "" {
		if n, err = s.need(ctx, c.Req); err != nil || n.Revoked != "" {
			return nil, n.Revoked, err
		}
	}
	workflows, err := s.Mirror.WorkflowFiles(ctx)
	if err != nil {
		return nil, "", fmt.Errorf("suite: read workflows: %w", err)
	}
	files, changed, at, err := s.proofInput(ctx, c.Base, c.Head)
	if err != nil {
		return nil, "", err
	}
	jobs, why := s.prover(workflows, changed).Cover(c.Dir, c.Argv, suite.Under(files, c.Dir), changed, at)
	if len(jobs) == 0 || c.Req == "" {
		return jobs, why, nil
	}
	n.Claims = append(n.Claims, suiteClaim{Dir: c.Dir, Argv: c.Argv, Jobs: jobs})
	return jobs, why, s.saveNeed(ctx, c.Req, n)
}

// headWorkflows are the workflow files of commit head, by path.
func (s *SuiteRuns) headWorkflows(ctx context.Context, files []string, head string) (map[string]string, error) {
	out := map[string]string{}
	for _, f := range files {
		if path.Dir(f) == ".github/workflows" && (strings.HasSuffix(f, ".yml") || strings.HasSuffix(f, ".yaml")) {
			text, _, err := s.Integ.FileAt(ctx, head, f)
			if err != nil {
				return nil, err
			}
			out[f] = text
		}
	}
	return out, nil
}

// Holds reports why the jobs recorded for req no longer prove its suites, read
// again from the workflows of the default branch and of head; "" when they do
// or nothing was left to CI. Once they do not, the requirement stays unproven.
func (s *SuiteRuns) Holds(ctx context.Context, req, head string) (string, error) {
	if s == nil || s.Mirror == nil || s.Integ == nil {
		return "", nil
	}
	n, err := s.need(ctx, req)
	if err != nil || len(n.Claims) == 0 || n.Revoked != "" {
		if len(n.Claims) == 0 {
			return "", err
		}
		return n.Revoked, err
	}
	base, err := s.Integ.MergeBase(ctx, head)
	if err != nil {
		return "", err
	}
	files, changed, at, err := s.proofInput(ctx, base, head)
	if err != nil {
		return "", err
	}
	def, err := s.Mirror.WorkflowFiles(ctx)
	if err != nil {
		return "", fmt.Errorf("suite: read workflows: %w", err)
	}
	own, err := s.headWorkflows(ctx, files, head)
	if err != nil {
		return "", err
	}
	for _, workflows := range []map[string]string{def, own} {
		p := s.prover(workflows, changed)
		for _, c := range n.Claims {
			jobs, why := p.Cover(c.Dir, c.Argv, suite.Under(files, c.Dir), changed, at)
			if why == "" && len(jobs) > 0 && !slices.ContainsFunc(jobs, func(j string) bool { return !slices.Contains(c.Jobs, j) }) {
				continue
			}
			n.Revoked = cmp.Or(why, fmt.Sprintf("证明 %q 的 CI job 变了", strings.Join(c.Argv, " ")))
			return n.Revoked, s.saveNeed(ctx, req, n)
		}
	}
	return "", nil
}

// Rechecking is called when a check of req starts: a requirement whose proof
// was revoked needs no job any more, the check runs its suites here.
func (s *SuiteRuns) Rechecking(ctx context.Context, req string) error {
	if s == nil {
		return nil
	}
	n, err := s.need(ctx, req)
	if err != nil || n.Revoked == "" || len(n.Claims) == 0 {
		return err
	}
	n.Claims = nil
	return s.saveNeed(ctx, req, n)
}

// Jobs is named plus the jobs recorded for req; a nil s records none.
func (s *SuiteRuns) Jobs(ctx context.Context, req string, named []string) ([]string, error) {
	if s == nil {
		return named, nil
	}
	n, err := s.need(ctx, req)
	if err != nil {
		return nil, err
	}
	have := slices.Clone(named)
	for _, c := range n.Claims {
		have = append(have, c.Jobs...)
	}
	slices.Sort(have)
	return slices.Compact(have), nil
}

// Health is the health check. The suites it left to CI are judged by CI's check
// runs of the head: a failed job fails the check, and a job without a verdict
// leaves the result reduced, which is no pass of the whole suite (D-732).
func (c Check) Health(ctx context.Context, prove bool, r stagecheck.HealthRequest) (stagecheck.Health, error) {
	env := c.Env()
	if prove {
		r.Left = &suite.Left{}
	}
	h, err := stagecheck.RunHealth(ctx, env, r)
	if prove {
		h.Left = *r.Left
	}
	if err != nil || !h.OK || len(h.Left.Jobs) == 0 {
		return h, err
	}
	checks, err := c.CI.ChecksForRef(ctx, ops.Call{Priority: gate.P2, Caller: gate.Caller{Role: "foreman"}}, c.Repo, r.Head)
	if err != nil {
		h.Reduced = true
		return h, nil
	}
	for _, job := range h.Left.Jobs {
		passed := false
		for _, run := range checks {
			switch {
			case run.Name != job || run.Status != "completed":
			case run.Conclusion == "success":
				passed = true
			case run.Conclusion == "failure" || run.Conclusion == "timed_out":
				h.OK, h.Command, h.Detail = false, []string{"CI", job}, "默认分支 head 的 CI job "+job+" 失败"
			}
		}
		h.Reduced = h.Reduced || !passed
	}
	h.Reduced = h.Reduced && h.OK
	return h, nil
}
