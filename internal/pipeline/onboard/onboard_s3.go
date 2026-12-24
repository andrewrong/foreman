package onboard

// Admission standard S3 (CI the project can be gated on), S5 (services
// declared well enough to be watched) and S6 (rules, credentials, identity),
// D-323 and D-324. S3 is required; S5 and S6 only warn. Every item also names
// what is wrong as findings: those a development session can fix go into the
// rectification requirement, the rest (config, credentials, repository
// settings) are listed for the owner.

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/andrewrong/foreman/internal/spec/model"
)

// ErrProtectionNA is what ObTarget.Protection returns when the repository's
// GitHub plan has no branch protection at all (a private repository on a Free
// account). The item is then not applicable: no warning, no owner action,
// since foreman is the only merger and checks PR CI before merging (D-327).
var ErrProtectionNA = errors.New("branch protection is not available on the repository's plan")

// protectionNAText is the status text of a not-applicable branch protection.
const protectionNAText = "分支保护不适用：私有仓库在当前 GitHub 套餐下没有分支保护，由 foreman 合并前核对 CI 代替"

// cached makes the target read its workflows, CI gaps and branch protection
// at most once per check: OB-7, OB-19, S3 and S6 share them.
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
	if p := t.Protection; p != nil {
		var known bool
		var cs []string
		var err error
		var done bool
		t.Protection = func(ctx context.Context) (bool, []string, error) {
			if !done {
				done = true
				known, cs, err = p(ctx)
			}
			return known, cs, err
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
		on, ok := doc["on"]
		if !ok {
			on = doc["true"] // a YAML 1.1 reader turns the key on into true
		}
		if mentionsPR(on) {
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

// s3Result is S3: the CI the project has can gate a merge. A target with
// neither CIGaps nor Protection leaves it out.
func s3Result(ctx context.Context, t ObTarget) (ObResult, bool) {
	if t.CIGaps == nil && t.Protection == nil {
		return ObResult{}, false
	}
	r := ObResult{ID: "S3", Status: ObPass, Actor: "owner（[[ci]]、分支保护）；开发会话（workflow）"}
	var fails, warns []string
	var notes string
	if t.CIGaps != nil {
		detail, gaps, err := t.CIGaps(ctx)
		switch {
		case err != nil:
			warns = append(warns, "无法读取或解析 CI workflow 文件，CI 覆盖未检查："+trunc(err.Error(), 200))
		case gaps > 0:
			fails = append(fails, "CI 覆盖有缺口（OB-19）："+detail)
			r.Findings = append(r.Findings, model.AdmissionFinding{Std: "S3", Reason: "CI 覆盖有缺口：" + detail, Hint: "在项目配置的 [[ci]] 补 l0、same_as 或带期限的 waive", Touch: "projects/<project>.toml", Owner: true})
		}
	}
	if t.Workflows != nil {
		switch files, err := t.Workflows(ctx); {
		case err != nil:
			warns = append(warns, "无法读取 .github/workflows，PR 触发未检查："+trunc(err.Error(), 200))
		case !prTriggered(files):
			fails = append(fails, "没有在 PR 上触发的 CI workflow（OB-14）")
			r.Findings = append(r.Findings, model.AdmissionFinding{Std: "S3", Reason: "没有在 pull_request 上触发的 CI workflow", Hint: "让 CI workflow 在 pull_request 上运行", Touch: ".github/workflows"})
		}
	}
	if t.Protection != nil {
		known, contexts, err := t.Protection(ctx)
		switch {
		case errors.Is(err, ErrProtectionNA):
			notes = "；" + protectionNAText
		case err != nil:
			warns = append(warns, "读取分支保护失败（只警告）："+trunc(err.Error(), 200))
			r.Findings = append(r.Findings, protectionUnreadable("读取失败："+trunc(err.Error(), 120)))
		case !known:
			warns = append(warns, "读不到默认分支的分支保护（token 无权限或未开启保护），必需状态检查未检查（只警告）")
			r.Findings = append(r.Findings, protectionUnreadable("token 读不到，或默认分支没有保护"))
		case len(contexts) == 0:
			fails = append(fails, "默认分支保护没有必需状态检查（OB-3）")
			r.Findings = append(r.Findings, model.AdmissionFinding{Std: "S3", Reason: "默认分支保护没有必需状态检查", Hint: "在仓库设置的分支保护里勾选必需状态检查", Touch: "repository settings", Owner: true})
		}
	}
	switch {
	case len(fails) > 0:
		r.Status = ObFail
	case len(warns) > 0:
		r.Status = ObWarn
	default:
		r.Detail = "CI 可作为合并闸门：覆盖无缺口、有 PR 触发、有必需状态检查"
		if notes != "" {
			r.Detail = "CI 可作为合并闸门：覆盖无缺口、有 PR 触发" + notes
		}
		return r, true
	}
	r.Detail = "CI 闸门不满足：" + strings.Join(append(fails, warns...), "；") + notes
	return r, true
}

func protectionUnreadable(why string) model.AdmissionFinding {
	return model.AdmissionFinding{Std: "S3", Reason: "读不到默认分支保护（" + why + "）", Hint: "给 token 读分支保护的权限，或在仓库设置里开启分支保护", Touch: "repository settings", Owner: true}
}

// s5Result is S5: every declared service names itself and its log file, the
// two things foreman can check without running anything (D-324).
func s5Result(t ObTarget) ObResult {
	r := ObResult{ID: "S5", Status: ObPass, Actor: "owner 补服务声明"}
	if len(t.Services) == 0 {
		r.Detail = "服务声明：没有声明服务，无需检查"
		return r
	}
	var bad []string
	for i, s := range t.Services {
		var miss []string
		if s.Name == "" {
			miss = append(miss, "name")
		}
		if s.LogPath == "" {
			miss = append(miss, "log_path")
		}
		if len(miss) > 0 {
			bad = append(bad, fmt.Sprintf("第 %d 个服务缺 %s", i+1, strings.Join(miss, "、")))
		}
	}
	if len(bad) == 0 {
		r.Detail = fmt.Sprintf("服务声明：%d 个服务都有 name 和 log_path", len(t.Services))
		return r
	}
	r.Status = ObWarn
	r.Detail = "服务声明不完整（只警告）：" + strings.Join(bad, "；")
	r.Findings = []model.AdmissionFinding{{Std: "S5", Reason: strings.Join(bad, "；"), Hint: "在项目配置的 [[services]] 补 name 与 log_path", Touch: "projects/<project>.toml", Owner: true}}
	return r
}

// s6Result is S6: rules for sessions (AGENTS.md or CLAUDE.md), a token that
// reads the repository, a noreply session identity and known branch rules.
func s6Result(ctx context.Context, t ObTarget, f LangFacts) ObResult {
	r := ObResult{ID: "S6", Status: ObPass, Actor: "开发会话（AGENTS.md）；owner（token、身份、分支规则）"}
	var bad []string
	add := func(why, hint, touch string, owner bool) {
		bad = append(bad, why)
		r.Findings = append(r.Findings, model.AdmissionFinding{Std: "S6", Reason: why, Hint: hint, Touch: touch, Owner: owner})
	}
	if !f.HasRules {
		add("仓库根目录没有 AGENTS.md 或 CLAUDE.md", "写 AGENTS.md：构建与测试命令、代码约定、不许碰的路径", "AGENTS.md", false)
	}
	if t.TokenProbe != nil {
		if err := t.TokenProbe(ctx); err != nil {
			add("token 读不到仓库："+trunc(err.Error(), 120), "检查项目 token 的仓库读权限", "credentials", true)
		}
	}
	if t.SessionEmail != "" && !strings.Contains(t.SessionEmail, "noreply") {
		add("会话 git 身份不是 noreply 地址", "把会话的 git 邮箱换成 GitHub noreply 地址", "git identity", true)
	}
	protNA := false
	if t.Protection != nil {
		known, _, err := t.Protection(ctx)
		if protNA = errors.Is(err, ErrProtectionNA); !protNA && (err != nil || !known) {
			add("默认分支的分支规则未知（读不到分支保护）", "给 token 读分支保护的权限", "repository settings", true)
		}
	}
	if len(bad) == 0 {
		r.Detail = "会话规则、凭据与身份：AGENTS.md 或 CLAUDE.md 在，token 可读，身份为 noreply，分支规则已知"
		if protNA {
			r.Detail = "会话规则、凭据与身份：AGENTS.md 或 CLAUDE.md 在，token 可读，身份为 noreply；" + protectionNAText
		}
		return r
	}
	r.Status = ObWarn
	r.Detail = "会话规则、凭据与身份不满足（只警告）：" + strings.Join(bad, "；")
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

func split(fs []model.AdmissionFinding) (code, owner []model.AdmissionFinding) {
	for _, f := range fs {
		if f.Owner {
			owner = append(owner, f)
		} else {
			code = append(code, f)
		}
	}
	return code, owner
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

// dispatch hands the code findings of a check to the rectification
// requirement and leaves the rest, once per distinct set, for the development
// window: they need configuration, credentials or repository settings, not the
// owner's decision (D-414).
func (o *Onboarding) dispatch(ctx context.Context, t ObTarget, st *obState) {
	code, owner := split(st.findings)
	if len(code) > 0 && t.Rectify != nil {
		t.Rectify(ctx, code)
	}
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
