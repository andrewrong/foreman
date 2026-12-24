package onboard

// The project admission standard (D-323, spec/design/onboarding.yaml
// standard): S1 (offline build and test, a static read) and S2 (sandbox test
// hygiene, read from the last health record's failing output). A failed
// required item keeps a new project unserved; for a project that was
// onboarded before it only warns until the rectification deadline, after
// which only intake is refused.

import (
	"context"
	"database/sql"
	"fmt"
	"path"
	"strings"
	"time"

	"github.com/andrewrong/foreman/internal/spec/model"
)

// RectifyDays is the default rectification period of an onboarded project,
// counted from its first admission check (D-323 3).
const RectifyDays = 30

const dateLayout = "2006-01-02"

func nodeLocks() []string {
	return []string{"package-lock.json", "pnpm-lock.yaml", "yarn.lock", "npm-shrinkwrap.json", "bun.lock", "bun.lockb"}
}

// missingLocks lists the roots without a lockfile: node roots with none of
// the supported lockfiles in the root or an ancestor directory, go roots whose
// go.mod requires modules but that have no go.sum.
func (p LangProbe) missingLocks(ctx context.Context, sha string, files []string, det model.Detection) []string {
	var out []string
	for _, r := range det.RootsOf("typescript") {
		found := false
		for d := r.Dir; ; d = path.Dir(d) {
			for _, l := range nodeLocks() {
				found = found || hasFile(files, path.Join(d, l))
			}
			if d == "." || d == "/" || found {
				break
			}
		}
		if !found {
			out = append(out, fmt.Sprintf("typescript(%s) 缺 package-lock.json、pnpm-lock.yaml、yarn.lock、bun.lock 或 bun.lockb", r.Dir))
		}
	}
	for _, r := range det.RootsOf("go") {
		mod := path.Join(r.Dir, "go.mod")
		if !hasFile(files, mod) || hasFile(files, path.Join(r.Dir, "go.sum")) {
			continue
		}
		if body, err := p.Tree.Blob(ctx, sha, mod); err == nil && requireRE.MatchString(body) {
			out = append(out, fmt.Sprintf("go(%s) 缺 go.sum", r.Dir))
		}
	}
	return out
}

// missingTools is the OB-9 fact: tools the detected languages need that
// mise.toml does not declare.
func missingTools(f LangFacts) []string {
	var missing []string
	for _, l := range f.Det.Langs() {
		p, ok := model.ProfileByLang(f.Profiles, l)
		if !ok {
			continue
		}
		for _, t := range p.Tools {
			if !f.Mise[t] {
				missing = append(missing, fmt.Sprintf("%s 需要 %s", l, t))
			}
		}
	}
	if f.Pnpm && !f.Mise["pnpm"] {
		missing = append(missing, "仓库使用 pnpm（pnpm-lock.yaml 或 packageManager）但没有声明 pnpm，沙箱里会报 pnpm: command not found")
	}
	if f.Bun && !f.Mise["bun"] {
		missing = append(missing, "仓库使用 bun（bun.lock、bun.lockb 或 packageManager）但没有声明 bun，沙箱里会报 bun: command not found")
	}
	return missing
}

// AdmissionResults returns S1 and S2 of the standard for the facts of one
// project (D-323). They carry the status the item has on its own: fail for a
// required item that is not met; the caller decides what a fail means.
func AdmissionResults(f LangFacts) []ObResult {
	return []ObResult{s1Result(f), s2Result(f)}
}

// admissionItems is S1..S3, S5 and S6 of one check (S4 is the health check's).
func admissionItems(ctx context.Context, t ObTarget, f LangFacts) []ObResult {
	ars := AdmissionResults(f)
	if r, ok := s3Result(ctx, t); ok {
		ars = append(ars, r)
	}
	return append(ars, s5Result(t), s6Result(ctx, t, f))
}

func s1Result(f LangFacts) ObResult {
	r := ObResult{ID: "S1", Status: ObPass, Actor: "开发会话（缺 lockfile）；owner（换包管理器、补 mise.toml）"}
	langs := f.Det.Langs()
	if len(langs) == 0 {
		r.Detail = "离线构建与测试：没有识别到语言，无需检查"
		return r
	}
	var bad, hints []string
	if len(f.Det.RootsOf("typescript")) > 0 && len(f.BadPM) > 0 {
		why, hint := "不支持的包管理器："+strings.Join(f.BadPM, "、"), "只支持 npm、pnpm、yarn、bun：换用其一并提交对应 lockfile，去掉 deno.lock 与 packageManager 里的其它取值"
		bad, hints = append(bad, why), append(hints, hint)
		r.Findings = append(r.Findings, model.AdmissionFinding{Std: "S1", Reason: why, Hint: hint, Touch: "package.json", Owner: true}) // the choice of package manager is the owner's
	}
	if len(f.NoLock) > 0 {
		why, hint := strings.Join(f.NoLock, "；"), "提交 lockfile，沙箱不联网，没有 lockfile 无法离线安装依赖"
		bad, hints = append(bad, why), append(hints, hint)
		r.Findings = append(r.Findings, model.AdmissionFinding{Std: "S1", Reason: why, Hint: hint, Touch: "lockfile"})
	}
	if tools := missingTools(f); !f.HasMise || len(tools) > 0 {
		why, hint := "仓库根目录没有 mise.toml", "在根目录 mise.toml 的 [tools] 声明各语言所需工具（含 pnpm 或 bun，若使用）"
		if f.HasMise {
			why = "mise.toml 未声明：" + strings.Join(tools, "；")
		}
		bad, hints = append(bad, why), append(hints, hint)
		r.Findings = append(r.Findings, model.AdmissionFinding{Std: "S1", Reason: why, Hint: hint, Touch: "mise.toml"})
	}
	if len(bad) == 0 {
		r.Detail = "离线构建与测试：lockfile、包管理器与 mise.toml 都满足：" + strings.Join(langs, "、")
		return r
	}
	r.Status = ObFail
	r.Detail = "离线构建与测试不满足：" + strings.Join(bad, "；") + "。整改提示：" + strings.Join(hints, "；")
	return r
}

func hygieneNames() map[string]string {
	return map[string]string{"H1": "沙箱外写入", "H2": "网络", "H3": "固定端口"}
}

func s2Result(f LangFacts) ObResult {
	r := ObResult{ID: "S2", Status: ObPass, Actor: "开发会话"}
	h := f.Hygiene
	switch {
	case !h.Known:
		r.Status, r.Actor = ObUnchecked, "foremand"
		r.Detail = "沙箱测试卫生：unknown，还没有最近一次体检结果（不算通过）"
	case len(h.Items) > 0:
		r.Status, r.Reported = ObFail, h.Env
		var parts []string
		for i, it := range h.Items {
			if i == 5 {
				parts = append(parts, fmt.Sprintf("另有 %d 项", len(h.Items)-5))
				break
			}
			parts = append(parts, fmt.Sprintf("%s %s：%s %s（%s）", it.Class, hygieneNames()[it.Class], it.Pkg, it.Test, it.Hint))
		}
		for _, it := range h.Items {
			r.Findings = append(r.Findings, model.AdmissionFinding{Std: "S2", Reason: fmt.Sprintf("%s %s：%s %s", it.Class, hygieneNames()[it.Class], it.Pkg, it.Test), Hint: it.Hint, Touch: it.Pkg})
		}
		r.Detail = "沙箱测试卫生不满足（最近一次体检的失败输出）：" + strings.Join(parts, "；")
	case h.OK:
		r.Detail = "沙箱测试卫生：最近一次体检通过"
	default:
		r.Status, r.Actor = ObUnchecked, "foremand"
		r.Detail = "沙箱测试卫生：unknown，最近一次体检因非沙箱原因失败（由 S4 报告）"
	}
	return r
}

// applyAdmission adds S1 and S2 to res and decides what a fail means. A new
// project keeps the fail (not served); a project that was onboarded has it
// downgraded to a warning, the deadline shown and kept in st for Accepting.
func (o *Onboarding) applyAdmission(ctx context.Context, t ObTarget, st *obState, res, ars []ObResult) []ObResult {
	for _, a := range ars {
		st.findings = append(st.findings, a.Findings...)
	}
	if !o.onboarded(ctx, t.Project) {
		return append(res, ars...)
	}
	deadline := o.deadline(ctx, t)
	for i := range res {
		if res[i].ID == "OB-12" && res[i].Status == ObFail { // the same S1 fact (D-322), not a block any more
			res[i].Status = ObWarn
			res[i].Detail += "；整改期至 " + deadline
		}
	}
	for _, a := range ars {
		if a.Status == ObFail {
			if st.refuse == "" {
				st.refuse = a.ID + " 不满足：" + a.Detail
			}
			a.Status = ObWarn
			a.Detail += "；整改期至 " + deadline
		}
		res = append(res, a)
	}
	st.deadline = deadline
	return res
}

// deadline is the last day of the rectification period (YYYY-MM-DD): the
// project's admission.rectify_until, else the date of the first admission
// check plus RectifyDays; the first date is recorded here, once.
func (o *Onboarding) deadline(ctx context.Context, t ObTarget) string {
	if _, err := time.Parse(dateLayout, t.RectifyUntil); err == nil {
		return t.RectifyUntil
	}
	today := o.Clock.Now().UTC().Format(dateLayout)
	since := today
	err := o.DB.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO admission_since(project, since) VALUES (?, ?)`, t.Project, today); err != nil {
			return err
		}
		return tx.QueryRowContext(ctx, `SELECT since FROM admission_since WHERE project = ?`, t.Project).Scan(&since)
	})
	d, perr := time.Parse(dateLayout, since)
	if err != nil || perr != nil {
		d, _ = time.Parse(dateLayout, today)
	}
	return d.AddDate(0, 0, RectifyDays).Format(dateLayout)
}

// Accepting tells whether the project takes new requirements (intake): false
// only for a project onboarded before D-323 that still fails a required item
// after its rectification deadline. The second value is the reason. Running
// requirements and sessions are not touched (D-323 3).
func (o *Onboarding) Accepting(project string) (bool, string) {
	st := o.get(project)
	if st == nil || st.refuse == "" {
		return true, ""
	}
	if o.Clock.Now().UTC().Format(dateLayout) > st.deadline {
		return false, "项目准入标准整改期已过（" + st.deadline + "）：" + st.refuse
	}
	return true, ""
}
