package check

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
)

// A gate run is kept as one log line; the last one of a project also in
// global.db meta, for status (D-692).

const gateRunKey = "privacy.gate."

// metaDB is the part of global.db the records need.
type metaDB interface {
	Read(context.Context, func(*sql.Tx) error) error
	Write(context.Context, func(*sql.Tx) error) error
}

// RecordGateRun logs run and keeps it as its project's last one. A record that
// cannot be saved is logged; the gate's result stands.
func RecordGateRun(ctx context.Context, global metaDB, logf func(string, ...any), r GateRun) {
	if logf == nil {
		logf = func(string, ...any) {}
	}
	logf("privacy gate: project=%s requirement=%s step=%s commit=%s result=%s version=%s global_words=%d project_words=%d rules=%s duration=%s",
		r.Project, r.Requirement, r.Step, r.Commit, r.Result, r.Version, r.GlobalWords, r.ProjectWords, r.Rules, r.Duration)
	v, err := json.Marshal(r)
	if err == nil {
		err = global.Write(ctx, func(tx *sql.Tx) error {
			_, err := tx.ExecContext(ctx, `INSERT INTO meta (key,value) VALUES (?,?) ON CONFLICT (key) DO UPDATE SET value = excluded.value`, gateRunKey+r.Project, string(v))
			return err
		})
	}
	if err != nil {
		logf("privacy gate: record of %s not saved: %v", r.Project, err)
	}
}

// GateLine is the status line of project: its last gate run and the word
// counts that run loaded.
func GateLine(global metaDB, project string) string {
	var v string
	var r GateRun
	err := global.Read(context.Background(), func(tx *sql.Tx) error {
		return tx.QueryRow(`SELECT value FROM meta WHERE key = ?`, gateRunKey+project).Scan(&v)
	})
	if err != nil || json.Unmarshal([]byte(v), &r) != nil {
		return project + "：没有运行记录"
	}
	result := map[string]string{"clean": "通过", "refused": "拒绝", "error": "出错"}[r.Result]
	rules := map[string]string{"word-lists": "内置规则+词表", "builtin-only": "仅内置规则", "not-run": "未扫描"}[r.Rules]
	line := fmt.Sprintf("%s：上次运行 %s，结果%s，%s，全局词 %d 个，项目词 %d 个（privguard %s）",
		project, r.At.Local().Format("2006-01-02 15:04 -0700"), result, rules, r.GlobalWords, r.ProjectWords, r.Version)
	if r.SuspiciousLines > 0 {
		line += fmt.Sprintf("；敏感词表有 %d 行可能匹配不到（不拦截），用 foreman privguard lists 看行号与原因", r.SuspiciousLines)
	}
	return line
}
