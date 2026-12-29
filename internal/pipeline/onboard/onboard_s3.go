package onboard

// Admission standard S3 (CI the project can be gated on) and S6 (session git
// identity), D-323 and D-681. S3 is required; S6 only warns. Every item also
// names what is wrong as findings; the ones only the owner's side can fix are
// noted to the development window.

import (
	"context"
	"database/sql"
	"fmt"
	"sort"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/andrewrong/foreman/internal/spec/model"
)

// cached makes the target read its workflows and CI gaps
// at most once per check: OB-7, OB-19 and S3 share them.
func cached(t ObTarget) ObTarget {
	if w := t.Workflows; w != nil {
		var files map[string]string
		var err error
		var done bool
		t.Workflows = func(ctx context.Context) (map[string]string, error) {
			if !done {
				done = true
				files, err = w(ctx)
			}
			return files, err
		}
	}
	if g := t.CIGaps; g != nil {
		var detail string
		var n int
		var err error
		var done bool
		t.CIGaps = func(ctx context.Context) (string, int, error) {
			if !done {
				done = true
				detail, n, err = g(ctx)
			}
			return detail, n, err
		}
	}
	return t
}

// prTriggered tells whether any workflow file runs on pull requests.
func prTriggered(files map[string]string) bool {
	for _, body := range files {
		var doc map[string]any
		if yaml.Unmarshal([]byte(body), &doc) != nil {
			continue
		}
		if mentionsPR(doc["on"]) {
			return true
		}
	}
	return false
}

func mentionsPR(on any) bool {
	isPR := func(s string) bool { return s == "pull_request" || s == "pull_request_target" }
	switch v := on.(type) {
	case string:
		return isPR(v)
	case []any:
		for _, e := range v {
			if s, ok := e.(string); ok && isPR(s) {
				return true
			}
		}
	case map[string]any:
		for k := range v {
			if isPR(k) {
				return true
			}
		}
	}
	return false
}

// s3Result is S3: the CI the project has can gate a merge. A target without
// CIGaps leaves it out.
func s3Result(ctx context.Context, t ObTarget) (ObResult, bool) {
	if t.CIGaps == nil {
		return ObResult{}, false
	}
	r := ObResult{ID: "S3", Status: ObPass, Actor: "owner（[[ci]]）；开发会话（workflow）"}
	var fails, warns []string
	detail, gaps, err := t.CIGaps(ctx)
	switch {
	case err != nil:
		warns = append(warns, "无法读取或解析 CI workflow 文件，CI 覆盖未检查："+trunc(err.Error(), 200))
	case gaps > 0:
		fails = append(fails, "CI 覆盖有缺口（OB-19）："+detail)
		r.Findings = append(r.Findings, model.AdmissionFinding{Std: "S3", Reason: "CI 覆盖有缺口：" + detail, Hint: "在项目配置的 [[ci]] 补 l0、same_as 或带期限的 waive", Owner: true})
	}
	if t.Workflows != nil {
		switch files, err := t.Workflows(ctx); {
		case err != nil:
			warns = append(warns, "无法读取 .github/workflows，PR 触发未检查："+trunc(err.Error(), 200))
		case !prTriggered(files):
			fails = append(fails, "没有在 PR 上触发的 CI workflow（OB-14）")
			r.Findings = append(r.Findings, model.AdmissionFinding{Std: "S3", Reason: "没有在 pull_request 上触发的 CI workflow", Hint: "让 CI workflow 在 pull_request 上运行"})
		}
	}
	switch {
	case len(fails) > 0:
		r.Status = ObFail
	case len(warns) > 0:
		r.Status = ObWarn
	default:
		r.Detail = "CI 可作为合并闸门：覆盖无缺口、有 PR 触发"
		return r, true
	}
	r.Detail = "CI 闸门不满足：" + strings.Join(append(fails, warns...), "；")
	return r, true
}

// s6Result is S6: a noreply session git identity; "" skips it.
func s6Result(t ObTarget) ObResult {
	r := ObResult{ID: "S6", Status: ObPass, Actor: "owner（身份）", Detail: "会话 git 身份是 noreply 地址"}
	if t.SessionEmail != "" && !strings.Contains(t.SessionEmail, "noreply") {
		why, hint := "会话 git 身份不是 noreply 地址", "把会话的 git 邮箱换成 GitHub noreply 地址"
		r.Status, r.Detail = ObWarn, why+"（只警告）"
		r.Findings = []model.AdmissionFinding{{Std: "S6", Reason: why, Hint: hint, Owner: true}}
	}
	return r
}

// ownerKey identifies a set of owner findings, to tell the owner once.
func ownerKey(fs []model.AdmissionFinding) string {
	var parts []string
	for _, f := range fs {
		parts = append(parts, f.Std+" "+f.Reason)
	}
	sort.Strings(parts)
	return strings.Join(parts, "\n")
}

func ownerFindings(fs []model.AdmissionFinding) (owner []model.AdmissionFinding) {
	for _, f := range fs {
		if f.Owner {
			owner = append(owner, f)
		}
	}
	return owner
}

// toldKey is the meta key of the owner-finding set last handed to the
// development window for project.
func toldKey(project string) string { return "admission_told/" + project }

// wasTold reports whether key is what project was last told; memory first, then
// the global database, so a restarted daemon does not tell a set again (D-414).
func (o *Onboarding) wasTold(ctx context.Context, project, key string) bool {
	o.mu.Lock()
	last, ok := o.told[project]
	o.mu.Unlock()
	if ok {
		return last == key
	}
	if o.DB == nil {
		return key == ""
	}
	var v string
	err := o.DB.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT value FROM meta WHERE key = ?`, toldKey(project)).Scan(&v)
	})
	if err != nil { // never told: only an empty set counts as told
		return key == ""
	}
	return v == key
}

func (o *Onboarding) remember(ctx context.Context, project, key string) {
	o.mu.Lock()
	if o.told == nil {
		o.told = map[string]string{}
	}
	o.told[project] = key
	o.mu.Unlock()
	if o.DB != nil {
		_ = o.DB.Write(ctx, func(tx *sql.Tx) error {
			_, err := tx.ExecContext(ctx, `INSERT INTO meta (key, value) VALUES (?, ?) ON CONFLICT (key) DO UPDATE SET value = excluded.value`, toldKey(project), key)
			return err
		})
	}
}

// dispatch leaves the findings marked Owner, once per distinct set, for the
// development window: they do not need the owner's decision (D-414).
func (o *Onboarding) dispatch(ctx context.Context, t ObTarget, st *obState) {
	owner := ownerFindings(st.findings)
	key := ownerKey(owner)
	if o.wasTold(ctx, t.Project, key) {
		return
	}
	if key != "" && t.NotifyMain != nil {
		var b strings.Builder
		fmt.Fprintf(&b, "项目 %s 的接入标准有需要配置、凭据或仓库设置才能解决的事项（owner 没有被推送，不用等他）：\n", t.Project)
		for _, f := range owner {
			fmt.Fprintf(&b, "- %s %s（%s）\n", f.Std, f.Reason, f.Hint)
		}
		b.WriteString("请处理或转给能处理的窗口；处理完 foreman note done 本条。")
		t.NotifyMain(ctx, b.String())
	}
	o.remember(ctx, t.Project, key)
}
