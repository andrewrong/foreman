package recover

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
)

// RecordRehearsal stores the latest onboarding rehearsal of a project (D-425);
// admission item S7 reads it. detail is the owner-facing report; baseSHA is the
// base head it ran on and configHash the hash of the project's configuration
// then.
func (o *Onboarding) RecordRehearsal(ctx context.Context, project string, passed bool, detail, baseSHA, configHash string) error {
	p := 0
	if passed {
		p = 1
	}
	return o.DB.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO onboarding_rehearsal(project, passed, at, detail, base_sha, config_hash) VALUES (?, ?, ?, ?, ?, ?)
			ON CONFLICT(project) DO UPDATE SET passed = excluded.passed, at = excluded.at, detail = excluded.detail,
				base_sha = excluded.base_sha, config_hash = excluded.config_hash`,
			project, p, o.Clock.Now().UTC().Format(time.RFC3339), detail, baseSHA, configHash)
		return err
	})
}

// s7Result is S7: the latest rehearsal passed. No record, or a failed one, is
// a fail; the daily recheck only reads the record, it never reruns it. A record
// stays valid when the base head moves, but not when the project's
// configuration changed since (cfgHash differs, "" = not tracked) (D-425).
func (o *Onboarding) s7Result(ctx context.Context, project, cfgHash string) ObResult {
	r := ObResult{ID: "S7", Status: ObFail, Actor: "owner 或开发会话按报告整改后运行 foreman onboard rehearse <项目>"}
	var passed int
	var at, detail, recorded string
	err := o.DB.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT passed, at, detail, config_hash FROM onboarding_rehearsal WHERE project = ?`, project).Scan(&passed, &at, &detail, &recorded)
	})
	switch {
	case errors.Is(err, sql.ErrNoRows):
		r.Detail = "接入演练：还没有演练记录，运行 foreman onboard rehearse " + project
	case err != nil:
		r.Detail = "接入演练：读取记录失败：" + err.Error()
	case passed == 1 && cfgHash != "" && recorded != cfgHash:
		r.Detail = "接入演练：项目配置已变更，最近一次（" + at + "）演练已过期；重新运行 foreman onboard rehearse " + project
	case passed == 1:
		r.Status, r.Detail = ObPass, "接入演练：最近一次（"+at+"）通过"
	default:
		r.Detail = "接入演练：最近一次（" + at + "）未通过：" + firstLine(detail) + "；修复后重新运行 foreman onboard rehearse " + project
	}
	return r
}

func firstLine(s string) string {
	return strings.TrimSpace(strings.SplitN(strings.TrimSpace(s), "\n", 2)[0])
}

// Item is the latest result of check item id of project, from the last check.
func (o *Onboarding) Item(project, id string) (ObResult, bool) {
	st := o.get(project)
	if st == nil {
		return ObResult{}, false
	}
	for _, r := range st.results {
		if r.ID == id {
			return r, true
		}
	}
	return ObResult{}, false
}
