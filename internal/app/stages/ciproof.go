package stages

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/andrewrong/foreman/internal/forge/ops"
	"github.com/andrewrong/foreman/internal/resource/gate"
	"github.com/andrewrong/foreman/internal/spec/suite"
	stagecheck "github.com/andrewrong/foreman/internal/stage/check"
)

func (s *SuiteRuns) needKey(req string) string {
	return "suiteneed/" + s.project + "/" + strings.TrimPrefix(req, "foreman/")
}

// Need adds jobs to those requirement req (its id or branch) left suites to
// (D-732): integrate and merge require them.
func (s *SuiteRuns) Need(ctx context.Context, req string, jobs []string) error {
	have, err := s.Jobs(ctx, req, jobs)
	if err != nil {
		return err
	}
	raw, _ := json.Marshal(have)
	return s.db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO meta (key, value) VALUES (?, ?) ON CONFLICT (key) DO UPDATE SET value = excluded.value`, s.needKey(req), string(raw))
		return err
	})
}

// Jobs is named plus the jobs recorded for req; a nil s records none.
func (s *SuiteRuns) Jobs(ctx context.Context, req string, named []string) ([]string, error) {
	if s == nil {
		return named, nil
	}
	var raw string
	err := s.db.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT value FROM meta WHERE key = ?`, s.needKey(req)).Scan(&raw)
	})
	var have []string
	if err == nil {
		err = json.Unmarshal([]byte(raw), &have)
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("suite: CI jobs of %s: %w", req, err)
	}
	have = append(have, named...)
	slices.Sort(have)
	return slices.Compact(have), nil
}

// Health is the health check. The suites it left to CI are judged by CI's check
// runs of the head: a failed job fails the check, and a job without a verdict
// leaves the result reduced, which is no pass of the whole suite (D-732).
func (c Check) Health(ctx context.Context, prove bool, r stagecheck.HealthRequest) (stagecheck.Health, error) {
	env := c.Env()
	env.Mirror = c.Mirror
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
