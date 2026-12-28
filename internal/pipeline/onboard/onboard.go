package onboard

// Project onboarding, the privacy part (spec/design/onboarding.yaml OB-4..OB-8,
// D-127, D-133): the checks, their record in global.db and the answer to "is
// this project served". The scheduler asks Served before it dispatches,
// reconciles or pushes anything for a project. The other OB items are listed
// as not yet checked and never block.

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/spec/model"
	"github.com/andrewrong/foreman/internal/store/sqlite"
	"github.com/andrewrong/privguard"
)

// Statuses of an onboarding check.
const (
	ObPass        = "pass"
	ObFail        = "fail"        // the project is not served
	ObUnconfirmed = "unconfirmed" // passes, but the owner has not confirmed the list (D-133)
	ObUnchecked   = "unchecked"   // not implemented yet: reported, never blocks
	ObWarn        = "warn"        // does not pass but is only reported until every language has a profile (D-133)
)

// Recheck periods: a project that is not served is looked at again soon (the
// owner may have fixed it, GitHub may have been unreachable); a served one
// once a day (onboarding.yaml).
const (
	ObRetryAfter   = 5 * time.Minute
	ObRecheckAfter = 24 * time.Hour
)

// ObResult is the outcome of one check. Detail names files, rules and counts,
// never matched text.
type ObResult struct {
	ID     string `json:"id"`
	Status string `json:"status"`
	Detail string `json:"detail"`
	Actor  string `json:"actor"` // who must act when Status is not pass
	// Findings are the admission items behind a not-met S item (D-323 4); not
	// persisted.
	Findings []model.AdmissionFinding `json:"-"`
	// Reported is true when the cause of a not-met item was already told to the
	// main window by another note, so no second note is made for it (D-546); not
	// persisted.
	Reported bool `json:"-"`
}

// ObTarget is one project to check. The functions are injected by the
// composition root (forge and git are not this package's to import).
type ObTarget struct {
	Project string
	// Tracking marks a tracking-only project: OB-8 is skipped (D-133).
	Tracking bool
	// GlobalTerms and ProjectTerms are the terms files (CF-13, D-127 2).
	GlobalTerms, ProjectTerms string
	// Workflows reads the files of .github/workflows at the branch the project works on
	// (OB-7, D-145); nil or an error fails the check.
	Workflows func(ctx context.Context) (map[string]string, error)
	// Scan scans the default branch of the project with the given terms
	// (OB-8); nil fails the check.
	Scan func(ctx context.Context, terms []string) (privguard.Baseline, error)
	// Langs gathers the facts of the language checks OB-9, OB-12, OB-13 and
	// OB-18 (D-135); base asks for the base L0 of every language too. Nil
	// leaves those items unchecked.
	Langs func(ctx context.Context, base bool) (LangFacts, error)
	// CIGaps compares the project's [[ci]] with the CI workflow files of the
	// default branch (OB-19, D-192): the text to show and how many gaps there
	// are. Nil leaves OB-19 out.
	CIGaps func(ctx context.Context) (detail string, gaps int, err error)
	// GoMod reads the root go.mod of the branch the project works on ("" when
	// it has none) for OB-20 (D-352); nil leaves OB-20 out.
	GoMod func(ctx context.Context) (string, error)
	// Rehearse turns on admission item S7, the latest onboarding rehearsal
	// (D-425); false leaves S7 unchecked.
	Rehearse bool
	// ConfigHash is the hash of the project's configuration in force now; a
	// passed rehearsal recorded with another hash is stale (D-425). Nil: no
	// staleness check.
	ConfigHash func() string
	// Base is true for an explicit `foreman onboard`: the base L0 runs.
	Base bool
	// RectifyUntil is the project's admission.rectify_until (YYYY-MM-DD, "" =
	// unset): the last day an onboarded project only warns about a failed
	// admission standard item (D-323 3).
	RectifyUntil string
	// Protection reads the default branch protection (OP-12, D-323 S3): known
	// is false when GitHub does not let the token read it; contexts are the
	// required status checks. Nil leaves that part of S3 and S6 unchecked.
	Protection func(ctx context.Context) (known bool, contexts []string, err error)
	// Services are the project's declared services (S5); none skips S5.
	Services []ServiceInfo
	// TokenProbe reads the repository with the project's token (S6, OB-2);
	// nil skips it.
	TokenProbe func(ctx context.Context) error
	// SessionEmail is the git identity of sessions (S6, OB-11); "" skips it.
	SessionEmail string
	// Rectify receives the items a development session can fix (D-323 4);
	// NotifyMain the message for the development window about those that need configuration or credentials (D-414; the owner is not pushed). Both optional.
	Rectify    func(ctx context.Context, fs []model.AdmissionFinding)
	NotifyMain func(ctx context.Context, text string)
}

// ServiceInfo is one declared service as S5 reads it.
type ServiceInfo struct {
	Name, LogPath string
}

type obState struct {
	// refuse is why intake is closed once deadline has passed: the failed
	// required admission item of an onboarded project (D-323 3); "" when none.
	refuse, deadline string
	findings         []model.AdmissionFinding // every admission finding of the check, owner ones too
	results          []ObResult
	baseline         *privguard.Baseline
	at               time.Time
	langs            *LangFacts // OB-18: what was detected (nil when not checked)
	gen              uint64     // Invalidate count seen when the check started (D-546)
}

// Onboarding keeps the latest results of every project it checked.
type Onboarding struct {
	DB    *sqlite.DB // global.db
	Clock clock.Clock

	runs  sync.Map   // project -> *sync.Mutex: one check of a project at a time; different projects overlap (D-364)
	terms sync.Mutex // the shared terms files are created and read by one check at a time
	mu    sync.Mutex // guards state and told
	state map[string]*obState
	told  map[string]string // project -> owner findings already notified
	stale map[string]uint64 // project -> Invalidate count (D-546)
}

// notYetChecked are the OB items outside this task: listed, not enforced.
func notYetChecked() []string {
	return []string{"OB-1", "OB-2", "OB-3", "OB-10", "OB-11", "OB-14", "OB-15", "OB-16", "OB-17"}
}

// Check runs OB-4..OB-8 for t, replaces the project's record and returns the
// results. A failed record write is returned as the error; the in-memory
// result, which decides Served, is kept regardless. When ctx is done once the
// items have run, their failures may be the cancellation itself: it returns no
// results and ctx's error, and nothing is kept, saved or dispatched (D-643).
func (o *Onboarding) Check(ctx context.Context, t ObTarget) ([]ObResult, error) {
	run, _ := o.runs.LoadOrStore(t.Project, &sync.Mutex{})
	run.(*sync.Mutex).Lock()
	defer run.(*sync.Mutex).Unlock()
	t = cached(t)
	var res []ObResult
	o.terms.Lock()
	res = append(res, o.globalTermsCheck(ctx, t.GlobalTerms))
	res = append(res, o.termsCheck("OB-5", "项目敏感词表", t.ProjectTerms, privguard.ProjectTermsTemplate, "owner 补充内容"))
	o.terms.Unlock()
	res = append(res, ObResult{ID: "OB-6", Status: ObPass, Detail: "出站隐私闸门常开；配置里没有关闭它的键（出现未知键即拒绝配置）", Actor: "foremand"})
	res = append(res, workflowCheck(ctx, t))
	var base *privguard.Baseline
	if !t.Tracking {
		var r8 ObResult
		r8, base = baselineCheck(ctx, t)
		res = append(res, r8)
	}
	o.mu.Lock()
	gen := o.stale[t.Project]
	o.mu.Unlock()
	st := &obState{baseline: base, at: o.Clock.Now(), gen: gen}
	res = append(res, langItems(ctx, t, st)...)
	if st.langs != nil && !t.Tracking {
		ars := admissionItems(ctx, t, *st.langs)
		if t.Rehearse {
			ars = append(ars, o.s7Result(ctx, t.Project, t.cfgHash()))
		}
		res = o.applyAdmission(ctx, t, st, res, ars)
	}
	if !t.Tracking && t.CIGaps != nil {
		res = append(res, o.ciItem(ctx, t))
	}
	if t.Workflows != nil && t.GoMod != nil {
		res = append(res, goSetupItem(ctx, t))
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	st.results = res
	o.mu.Lock()
	if o.state == nil {
		o.state = map[string]*obState{}
	}
	o.state[t.Project] = st
	o.mu.Unlock()
	err := o.save(ctx, t.Project, st)
	if len(failed(res)) == 0 {
		if merr := o.markOnboarded(ctx, t.Project, st.at); err == nil {
			err = merr
		}
	}
	o.dispatch(ctx, t, st)
	return res, err
}

// termsCheck is OB-4 and OB-5: the list exists (created from the template
// when missing) and is readable. A global list without term
// lines is unconfirmed; a project list without them is a pass (D-146).
func (o *Onboarding) termsCheck(id, what, path, template, actor string) ObResult {
	r := ObResult{ID: id, Actor: actor}
	note := ""
	if created, err := privguard.EnsureTermsFile(path, template); err != nil {
		r.Status, r.Detail, r.Actor = ObFail, what+"不存在且无法按模板创建："+err.Error(), "foremand"
		return r
	} else if created {
		note = "（刚按模板创建）"
	}
	switch privguard.StateOfTerms(path) {
	case privguard.TermsFilled:
		r.Status, r.Detail, r.Actor = ObPass, what+"可读，有词条"+note, "foremand"
	case privguard.TermsEmpty:
		if id == "OB-5" { // a comment-only project list confirms there are no extra terms; the global list applies (D-146)
			r.Status, r.Detail, r.Actor = ObPass, what+"可读，只有注释：没有额外敏感词，全局词表适用"+note, "foremand"
			break
		}
		r.Status, r.Detail = ObUnconfirmed, what+"只有注释，未经 owner 确认（不阻断）"+note
	default:
		r.Status, r.Detail, r.Actor = ObFail, what+"不可读（权限或体积超限）", "owner 修复文件"
	}
	return r
}

// globalTermsCheck is OB-4. The list is created from the template on first
// setup only: once any check has recorded OB-4, a missing file is a lost list,
// and creating an empty one would silently drop the owner's words (D-662).
func (o *Onboarding) globalTermsCheck(ctx context.Context, path string) ObResult {
	const id, what, actor = "OB-4", "全局敏感词表", "owner 补充内容"
	if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) {
		var seen bool
		err := o.DB.Read(ctx, func(tx *sql.Tx) error {
			return tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM onboarding_checks WHERE ob_id = ?)`, id).Scan(&seen)
		})
		if err != nil || seen {
			return ObResult{ID: id, Status: ObFail, Detail: what + "缺失：之前检查过，不再自动创建；推送和需求草稿一律拒绝", Actor: "owner 恢复 config/sensitive-terms.txt"}
		}
	}
	return o.termsCheck(id, what, path, privguard.GlobalTermsTemplate, actor)
}

// workflowCheck is OB-7.
func workflowCheck(ctx context.Context, t ObTarget) ObResult {
	r := ObResult{ID: "OB-7", Actor: "owner 添加 workflow"}
	if t.Workflows == nil {
		r.Status, r.Detail, r.Actor = ObFail, "无法读取仓库的 .github/workflows", "foremand"
		return r
	}
	files, err := t.Workflows(ctx)
	if err != nil {
		r.Status, r.Detail, r.Actor = ObFail, "读取 .github/workflows 失败："+trunc(err.Error(), 200), "foremand 稍后重试"
		return r
	}
	if names := privguard.SecretScanWorkflows(files); len(names) > 0 {
		r.Status, r.Detail, r.Actor = ObPass, "密钥扫描 workflow："+strings.Join(names, ", "), "foremand"
		return r
	}
	r.Status, r.Detail = ObFail, fmt.Sprintf("仓库的 .github/workflows（%d 个文件）里没有在 PR 或推送上运行密钥扫描（gitleaks 或同等工具）的 workflow", len(files))
	return r
}

// baselineCheck is OB-8: only a hit of the terms lists fails it.
func baselineCheck(ctx context.Context, t ObTarget) (ObResult, *privguard.Baseline) {
	r := ObResult{ID: "OB-8", Actor: "owner 修复或从词表删除该词"}
	terms, err := privguard.LoadTermsAll(t.GlobalTerms, t.ProjectTerms)
	if err != nil {
		r.Status, r.Detail, r.Actor = ObFail, "敏感词表不可读，无法扫描", "owner 修复文件"
		return r, nil
	}
	if t.Scan == nil {
		r.Status, r.Detail, r.Actor = ObFail, "无法扫描默认分支", "foremand"
		return r, nil
	}
	b, err := t.Scan(ctx, terms)
	if err != nil {
		r.Status, r.Detail, r.Actor = ObFail, "扫描默认分支失败："+trunc(err.Error(), 200), "foremand 稍后重试"
		return r, nil
	}
	r.Detail = fmt.Sprintf("基线 %s：扫描 %d 个文件，跳过 %d 个二进制或大文件；共 %d 处命中，其中敏感词表 %d 处（其余只报告）",
		short(b.Ref), b.Files, b.Skipped, b.Total(), b.TermHits())
	if b.TermHits() > 0 {
		r.Status = ObFail
		return r, &b
	}
	r.Status, r.Actor = ObPass, "owner 看报告"
	return r, &b
}

// langItems runs the language checks (D-135); a target without Langs leaves
// them unchecked, a failure to gather the facts is reported as a warning.
func langItems(ctx context.Context, t ObTarget, st *obState) []ObResult {
	if t.Langs == nil {
		return nil
	}
	f, err := t.Langs(ctx, t.Base)
	if err != nil {
		return []ObResult{{ID: "OB-18", Status: ObWarn, Detail: "无法读取默认分支来识别语言：" + trunc(err.Error(), 200), Actor: "foremand 稍后重试"}}
	}
	st.langs = &f
	return LangResults(f, t.Tracking)
}

func (o *Onboarding) save(ctx context.Context, project string, st *obState) error {
	at := st.at.UTC().Format(time.RFC3339)
	var summary []byte
	if st.baseline != nil {
		var err error
		if summary, err = json.Marshal(st.baseline.Kinds); err != nil {
			return err
		}
	}
	return o.DB.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM onboarding_checks WHERE project = ?`, project); err != nil {
			return err
		}
		for _, r := range st.results {
			if _, err := tx.ExecContext(ctx, `INSERT INTO onboarding_checks(project, ob_id, status, detail, actor, checked_at) VALUES (?, ?, ?, ?, ?, ?)`,
				project, r.ID, r.Status, r.Detail, r.Actor, at); err != nil {
				return err
			}
		}
		if err := saveLangs(ctx, tx, project, st, at); err != nil {
			return err
		}
		if st.baseline == nil {
			return nil
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO onboarding_baseline(project, ref, files, skipped, summary, checked_at) VALUES (?, ?, ?, ?, ?, ?)
			ON CONFLICT(project) DO UPDATE SET ref = excluded.ref, files = excluded.files, skipped = excluded.skipped, summary = excluded.summary, checked_at = excluded.checked_at`,
			project, st.baseline.Ref, st.baseline.Files, st.baseline.Skipped, string(summary), at)
		return err
	})
}

func (o *Onboarding) get(project string) *obState {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.state[project]
}

// Served is false until the project has been checked and for as long as any
// check failed (D-127: no sessions, no push, no PR).
func (o *Onboarding) Served(project string) bool {
	st := o.get(project)
	if st == nil {
		return false
	}
	return len(failed(st.results)) == 0
}

// Invalidate marks the project's check out of date, so the next pass checks it
// at once: something its results are derived from (the health record) changed
// (D-546). A check that started before the call does not clear the mark.
func (o *Onboarding) Invalidate(project string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.stale == nil {
		o.stale = map[string]uint64{}
	}
	o.stale[project]++
}

// NoteHygiene is told what the latest health record says (D-546): it
// invalidates the project only when that changes S2's outcome, so a record
// that leaves S2 as it was (or a project without S2) costs no recheck (and no GitHub reads).
func (o *Onboarding) NoteHygiene(project string, h model.Hygiene) {
	now := s2Result(LangFacts{Hygiene: h})
	was, ok := o.Item(project, "S2")
	if !ok || (was.Status == now.Status && was.Reported == now.Reported && (now.Status != ObFail || was.Detail == now.Detail)) {
		return // nothing derived from the record, or nothing that changed
	}
	o.Invalidate(project)
}

// Due reports whether the project should be checked again at now.
func (o *Onboarding) Due(project string, now time.Time) bool {
	st := o.get(project)
	if st == nil {
		return true
	}
	o.mu.Lock()
	changed := o.stale[project] != st.gen
	o.mu.Unlock()
	if changed {
		return true
	}
	if len(failed(st.results)) > 0 {
		return now.Sub(st.at) >= ObRetryAfter
	}
	return now.Sub(st.at) >= ObRecheckAfter
}

func failed(rs []ObResult) []ObResult {
	var out []ObResult
	for _, r := range rs {
		if r.Status == ObFail {
			out = append(out, r)
		}
	}
	return out
}

// Lines are the `foreman status` lines: one per failed item, saying which
// item and who must act, and one per list not yet confirmed by the owner.
func (o *Onboarding) Lines() []string {
	o.mu.Lock()
	names := make([]string, 0, len(o.state))
	for n := range o.state {
		names = append(names, n)
	}
	o.mu.Unlock()
	sort.Strings(names)
	var out []string
	for _, n := range names {
		st := o.get(n)
		for _, r := range st.results {
			switch r.Status {
			case ObFail:
				out = append(out, fmt.Sprintf("%s：不服务（未通过接入检查）%s 未通过：%s（由 %s 处理）", n, r.ID, r.Detail, r.Actor))
			case ObUnconfirmed:
				out = append(out, fmt.Sprintf("%s：%s 未经 owner 确认：%s", n, r.ID, r.Detail))
			case ObWarn:
				out = append(out, fmt.Sprintf("%s：%s 未通过（只报告，不阻断，D-133）：%s（由 %s 处理）", n, r.ID, r.Detail, r.Actor))
			}
		}
		for _, f := range st.findings {
			if f.Owner {
				out = append(out, fmt.Sprintf("%s：%s 需 owner 处理：%s（%s）", n, f.Std, f.Reason, f.Hint))
			}
		}
	}
	return out
}

// Report is what `foreman onboard` prints for a project: every OB item by id
// with its status and who must act, the OB-8 baseline by kind, and the items
// not yet checked.
func (o *Onboarding) Report(project string) string {
	st := o.get(project)
	if st == nil {
		return project + "：尚未检查\n"
	}
	var b strings.Builder
	verdict := "通过隐私项，开始服务"
	if len(failed(st.results)) > 0 {
		verdict = "未通过，不服务（不派会话、不推送、不开 PR）"
	}
	fmt.Fprintf(&b, "项目 %s 接入检查（隐私项 OB-4..OB-8 强制；语言项 OB-9、OB-12、OB-13、OB-18 只报告）：%s\n", project, verdict)
	label := map[string]string{ObPass: "通过", ObFail: "未通过", ObUnconfirmed: "通过（未经 owner 确认）", ObUnchecked: "尚未检查", ObWarn: "未通过（只报告，不阻断）"}
	for _, r := range st.results {
		fmt.Fprintf(&b, "  %s  %s  %s\n", r.ID, label[r.Status], r.Detail)
		if r.Status != ObPass {
			fmt.Fprintf(&b, "        由 %s 处理\n", r.Actor)
		}
	}
	if st.baseline != nil {
		b.WriteString("\nOB-8 隐私基线（按规则与类别；只给处数与文件，不含命中文本）\n")
		if len(st.baseline.Kinds) == 0 {
			b.WriteString("  无命中\n")
		}
		for _, k := range st.baseline.Kinds {
			var files []string
			for _, f := range k.Top {
				files = append(files, fmt.Sprintf("%s(%d)", f.File, f.Count))
			}
			fmt.Fprintf(&b, "  %s/%s：%d 处；最多的文件 %s\n", k.Rule, k.Kind, k.Count, strings.Join(files, ", "))
		}
	}
	b.WriteString("\n尚未检查（只报告，不阻断）：" + strings.Join(notYetChecked(), ", ") + "\n")
	return b.String()
}

// Failures returns the failed results of the latest check of project.
func (o *Onboarding) Failures(project string) []ObResult {
	if st := o.get(project); st != nil {
		return failed(st.results)
	}
	return nil
}

// Unsettled lists the projects whose latest check has an admission item that
// really blocks dispatch: failed, which is what makes Served false. Unchecked
// items block nothing and are not listed; neither is a failure whose cause the
// health check already told the main window about (D-546, amending D-428). Each
// project comes with those items and their reasons; the daemon routes a stall
// from it at runtime.
func (o *Onboarding) Unsettled() map[string]string {
	o.mu.Lock()
	defer o.mu.Unlock()
	out := map[string]string{}
	for project, st := range o.state {
		var parts []string
		for _, r := range st.results {
			if strings.HasPrefix(r.ID, "S") && r.Status == ObFail && !r.Reported { // admission items
				parts = append(parts, r.ID+"（"+r.Status+"）："+r.Detail)
			}
		}
		if len(parts) > 0 {
			out[project] = strings.Join(parts, "；")
		}
	}
	return out
}

func trunc(s string, n int) string {
	if len(s) > n {
		return s[:n] + "..."
	}
	return s
}

func short(sha string) string { return trunc(sha, 8) }

// Roots returns the language roots detected for project by the latest check.
func (o *Onboarding) Roots(project string) []model.Root {
	if st := o.get(project); st != nil && st.langs != nil {
		return st.langs.Det.Roots
	}
	return nil
}

func saveLangs(ctx context.Context, tx *sql.Tx, project string, st *obState, at string) error {
	if _, err := tx.ExecContext(ctx, `DELETE FROM onboarding_languages WHERE project = ?`, project); err != nil {
		return err
	}
	if st.langs == nil {
		return nil
	}
	for _, r := range st.langs.Det.Roots {
		if _, err := tx.ExecContext(ctx, `INSERT INTO onboarding_languages(project, lang, root, head, checked_at) VALUES (?, ?, ?, ?, ?)`,
			project, r.Lang, r.Dir, st.langs.Head, at); err != nil {
			return err
		}
	}
	return nil
}

// SavedRoots reads the roots the latest check of a previous daemon recorded
// for project.
func (o *Onboarding) SavedRoots(ctx context.Context, project string) ([]model.Root, error) {
	var out []model.Root
	err := o.DB.Read(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT lang, root FROM onboarding_languages WHERE project = ? ORDER BY lang, root`, project)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var r model.Root
			if err := rows.Scan(&r.Lang, &r.Dir); err != nil {
				return err
			}
			out = append(out, r)
		}
		return rows.Err()
	})
	return out, err
}

func (t ObTarget) cfgHash() string {
	if t.ConfigHash == nil {
		return ""
	}
	return t.ConfigHash()
}
