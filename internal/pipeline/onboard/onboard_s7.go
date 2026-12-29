package onboard

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
)

// RecordRehearsal stores the latest onboarding rehearsal of a project (D-425);
// admission item S7 reads it. detail is the owner-facing report; baseSHA is the
// base head it ran on. The config_hash column is left empty: a passed record no
// longer expires with the configuration (D-681).
func (o *Onboarding) RecordRehearsal(ctx context.Context, project string, passed bool, detail, baseSHA string) error {
	p := 0
	if passed {
		p = 1
	}
	return o.DB.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO onboarding_rehearsal(project, passed, at, detail, base_sha, config_hash) VALUES (?, ?, ?, ?, ?, '')
			ON CONFLICT(project) DO UPDATE SET passed = excluded.passed, at = excluded.at, detail = excluded.detail,
				base_sha = excluded.base_sha, config_hash = excluded.config_hash`,
			project, p, o.Clock.Now().UTC().Format(time.RFC3339), detail, baseSHA)
		return err
	})
}

// s7Result is S7: the latest rehearsal passed. No record, or a failed one, is
// a fail; the daily recheck only reads the record, it never reruns it. A passed
// record stays valid when the base head or the project's configuration moves
// (D-425, D-681): the health check reruns L0 under the current configuration.
func (o *Onboarding) s7Result(ctx context.Context, project string) ObResult {
	r := ObResult{ID: "S7", Status: ObFail, Actor: "owner 或开发会话按报告整改后运行 foreman onboard rehearse <项目>"}
	var passed int
	var at, detail string
	err := o.DB.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT passed, at, detail FROM onboarding_rehearsal WHERE project = ?`, project).Scan(&passed, &at, &detail)
	})
	switch {
	case errors.Is(err, sql.ErrNoRows):
		r.Detail = "接入演练：还没有演练记录，运行 foreman onboard rehearse " + project
	case err != nil:
		r.Detail = "接入演练：读取记录失败：" + err.Error()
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
