package onboard

// Onboarding, the language part (OB-9, OB-12, OB-13, OB-18; D-133, D-135): the
// results are computed from facts the composition root gathers (a checkout of
// the default branch, mise.toml, the warm cache, the base L0). Until every
// language has a profile they are reported and never block (ObWarn).

import (
	"context"
	"errors"
	"fmt"
	"path"
	"regexp"
	"sort"
	"strings"

	"github.com/andrewrong/foreman/internal/spec/model"
)

// LangFacts is what the language checks decide from.
type LangFacts struct {
	Head     string // commit of the default branch the facts are from
	Det      model.Detection
	Profiles []model.Profile
	HasMise  bool            // the repository root has a mise.toml
	HasRules bool            // the repository root has an AGENTS.md or CLAUDE.md (S6)
	Mise     map[string]bool // tools mise.toml declares
	// Pnpm is true when the repository uses pnpm: a pnpm-lock.yaml, or a
	// package.json whose packageManager is pnpm (OB-9).
	Pnpm bool
	// Bun is true when the repository uses bun: a bun.lock or bun.lockb, or a
	// package.json whose packageManager is bun (D-349).
	Bun bool
	// BadPM lists the files that name a node package manager the dependency
	// prepare cannot install with (not npm, pnpm, yarn or bun), e.g. "deno.lock"
	// or "package.json (packageManager deno)" (D-322, D-349).
	BadPM []string
	// NoLock lists the roots that have no lockfile (D-323 S1), e.g.
	// "go(.) 缺 go.sum".
	NoLock []string
	// Hygiene is the sandbox hygiene verdict of the last health record (D-323
	// S2); zero (not Known) without one.
	Hygiene model.Hygiene
	// ToolchainErr is why mise could not resolve the declared tools to installed
	// versions ("" when it could).
	ToolchainErr string
	// Warm tells per language whether its caches are warm; WarmNote says why not.
	Warm     map[string]bool
	WarmNote map[string]string
	// BaseRun is true when the base L0 was run for this check (an explicit
	// `foreman onboard`); Base then has one entry per language.
	BaseRun bool
	Base    map[string]model.LangBase
}

// LangResults returns OB-9, OB-12, OB-13 and OB-18. tracking restricts it to
// OB-18 (tracking-only projects, onboarding.yaml).
func LangResults(f LangFacts, tracking bool) []ObResult {
	rs := []ObResult{detectResult(f)}
	if tracking {
		return rs
	}
	return append(rs, toolsResult(f), warmResult(f), baseResult(f))
}

func rootsText(f LangFacts, lang string) string {
	var dirs []string
	for _, r := range f.Det.RootsOf(lang) {
		dirs = append(dirs, r.Dir)
	}
	return lang + "(" + strings.Join(dirs, ", ") + ")"
}

func unlisted(us []model.Unlisted) string {
	var parts []string
	for _, u := range us {
		s := fmt.Sprintf("%s %d 个文件", u.Lang, u.Files)
		if u.Manifest {
			s += "、有清单"
		}
		parts = append(parts, s)
	}
	return strings.Join(parts, "；")
}

// detectResult is OB-18.
func detectResult(f LangFacts) ObResult {
	r := ObResult{ID: "OB-18", Status: ObPass, Actor: "foremand"}
	var found []string
	for _, l := range f.Det.Langs() {
		found = append(found, rootsText(f, l))
	}
	if len(found) == 0 {
		found = []string{"无"}
	}
	r.Detail = fmt.Sprintf("分支提交 %s 识别到的语言与根：%s", short(f.Head), strings.Join(found, "、"))
	if len(f.Det.NoProfile) > 0 {
		r.Status, r.Actor = ObWarn, "开发会话补 profile，或在项目配置声明 languages_excluded（该键尚未实现）"
		r.Detail += "；没有 profile 的语言：" + unlisted(f.Det.NoProfile)
	}
	if len(f.Det.NoRoot) > 0 {
		r.Status, r.Actor = ObWarn, "owner 补清单文件，或开发会话补 profile 的识别规则"
		r.Detail += "；有 profile 但没有清单文件的语言（无法跑 L0）：" + unlisted(f.Det.NoRoot)
	}
	if len(f.Det.Reported) > 0 {
		r.Detail += "；零散文件（少于 5 个且无清单，只报告）：" + unlisted(f.Det.Reported)
	}
	return r
}

// toolsResult is OB-9: every detected language's tools are declared in mise.toml.
func toolsResult(f LangFacts) ObResult {
	r := ObResult{ID: "OB-9", Status: ObPass, Actor: "owner 合入 mise.toml"}
	langs := f.Det.Langs()
	if len(langs) == 0 {
		r.Detail = "没有识别到语言，无需工具"
		return r
	}
	missing := missingTools(f)
	switch {
	case !f.HasMise:
		r.Status, r.Detail = ObWarn, "仓库根目录没有 mise.toml（"+strings.Join(missing, "；")+"）"
	case len(missing) > 0:
		r.Status, r.Detail = ObWarn, "mise.toml 未声明："+strings.Join(missing, "；")+"（该语言的 L0 暂时跳过，补上后恢复）"
	case f.ToolchainErr != "":
		r.Status, r.Detail = ObWarn, "工具已声明但无法解析到已安装版本："+trunc(f.ToolchainErr, 200)
	default:
		r.Detail = "各语言所需工具都已在 mise.toml 声明：" + strings.Join(langs, "、")
	}
	return r
}

// warmResult is OB-12.
func warmResult(f LangFacts) ObResult {
	r := ObResult{ID: "OB-12", Status: ObPass, Actor: "foremand"}
	if len(f.BadPM) > 0 && len(f.Det.RootsOf("typescript")) > 0 {
		r.Status, r.Actor = ObFail, "owner 改用 npm、pnpm、yarn 或 bun（lockfile 与 packageManager），或开发会话为该管理器补 profile"
		r.Detail = "依赖准备不支持该 node 包管理器（只支持 npm、pnpm、yarn、bun），验收与 L0 都装不上依赖：" + strings.Join(f.BadPM, "、")
		return r
	}
	langs := f.Det.Langs()
	if len(langs) == 0 {
		r.Detail = "没有识别到语言，无需预热"
		return r
	}
	var parts []string
	for _, l := range langs {
		if f.Warm[l] {
			parts = append(parts, l+" 已预热")
			continue
		}
		r.Status, r.Actor = ObWarn, "foremand 在下次默认分支更新后预热；失败原因见 daemon 日志"
		s := l + " 未预热"
		if n := f.WarmNote[l]; n != "" {
			s += "（" + trunc(n, 160) + "）"
		}
		parts = append(parts, s)
	}
	r.Detail = strings.Join(parts, "；")
	return r
}

// baseResult is OB-13.
func baseResult(f LangFacts) ObResult {
	r := ObResult{ID: "OB-13", Status: ObPass, Actor: "foremand"}
	langs := f.Det.Langs()
	switch {
	case len(langs) == 0:
		r.Detail = "没有识别到语言，无 L0 可跑"
		return r
	case !f.BaseRun && len(f.Base) == 0:
		r.Status = ObUnchecked
		r.Detail = "每种语言的基线 L0 只在执行 foreman onboard <项目> 时运行（耗时较长）"
		return r
	}
	var parts []string
	sort.Strings(langs)
	for _, l := range langs {
		b, ok := f.Base[l]
		switch {
		case !ok:
			parts = append(parts, l+" 未运行")
		case b.OK:
			parts = append(parts, l+" 通过："+b.Detail)
		default:
			r.Status, r.Actor = ObWarn, "开发会话修复该语言的 L0 或环境"
			parts = append(parts, l+" 未通过："+b.Detail)
		}
	}
	r.Detail = strings.Join(parts, "；")
	return r
}

// TreeSource reads the default branch of a project without a checkout.
type TreeSource interface {
	DefaultHead(ctx context.Context) (string, error)
	TreeFiles(ctx context.Context, sha string) ([]string, error)
	Blob(ctx context.Context, sha, path string) (string, error)
}

// LangProbe gathers the LangFacts of a project; the composition root fills the
// functions (a tracking-only project needs Tree and Profiles only).
type LangProbe struct {
	Tree     TreeSource
	Profiles []model.Profile
	Tracking bool
	// Head, if set, is the commit the facts are read from instead of the
	// mirror's default branch (a tracking-only project reads its tracked
	// branch, D-149).
	Head func(ctx context.Context) (string, error)
	// ParseMise returns the tools a mise.toml declares; CheckMise asks mise
	// whether they resolve to installed versions (nil: not asked).
	ParseMise func(content string) map[string]bool
	CheckMise func(ctx context.Context, content string) error
	// CacheWarm tells whether the project cache holds directory name ("" asks
	// whether it was warmed at all); WarmNotes are the language warm-ups that
	// failed, by language.
	CacheWarm func(name string) bool
	WarmNotes func() map[string]string
	// GoBase is the go verdict of the project health check (D-104) for sha
	// only: a verdict of another head, or of other settings, is no verdict
	// (D-201). Base runs the whole-project L0 of a language on sha (mise is
	// the tools mise.toml declares), which is also go's answer when GoBase has
	// none. false: no verdict.
	GoBase func(sha string) (model.LangBase, bool)
	Base   func(ctx context.Context, sha string, p model.Profile, mise map[string]bool) (model.LangBase, bool)
	// Hygiene classifies the last health record's failing output (D-323 S2);
	// nil: no verdict.
	Hygiene func() model.Hygiene
}

// Facts reads the default branch and fills LangFacts; base also runs the base L0.
func (p LangProbe) Facts(ctx context.Context, base bool) (LangFacts, error) {
	if len(p.Profiles) == 0 {
		return LangFacts{}, errors.New("no language profiles are loaded")
	}
	head := p.Tree.DefaultHead
	if p.Head != nil {
		head = p.Head
	}
	sha, err := head(ctx)
	if err != nil {
		return LangFacts{}, err
	}
	files, err := p.Tree.TreeFiles(ctx, sha)
	if err != nil {
		return LangFacts{}, err
	}
	attrs := ""
	if hasFile(files, ".gitattributes") {
		attrs, _ = p.Tree.Blob(ctx, sha, ".gitattributes")
	}
	f := LangFacts{Head: sha, Profiles: p.Profiles, Det: model.Detect(p.Profiles, files, attrs), Mise: map[string]bool{}}
	if p.Tracking {
		return f, nil
	}
	f.Pnpm = p.usesPnpm(ctx, sha, files, f.Det)
	f.Bun = p.usesBun(ctx, sha, files, f.Det)
	f.BadPM = p.unsupportedPM(ctx, sha, files, f.Det)
	f.NoLock = p.missingLocks(ctx, sha, files, f.Det)
	if p.Hygiene != nil {
		f.Hygiene = p.Hygiene()
	}
	f.HasRules = hasFile(files, "AGENTS.md") || hasFile(files, "CLAUDE.md")
	if f.HasMise = hasFile(files, "mise.toml"); f.HasMise {
		body, err := p.Tree.Blob(ctx, sha, "mise.toml")
		switch {
		case err != nil:
			f.ToolchainErr = err.Error()
		default:
			f.Mise = p.ParseMise(body)
			if p.CheckMise != nil {
				if cerr := p.CheckMise(ctx, body); cerr != nil {
					f.ToolchainErr = cerr.Error()
				}
			}
		}
	}
	f.Warm, f.WarmNote = p.warmState(f.Det), p.WarmNotes()
	if base {
		f.BaseRun, f.Base = true, p.baseState(ctx, sha, f)
	}
	return f, nil
}

func hasFile(files []string, name string) bool {
	for _, f := range files {
		if f == name {
			return true
		}
	}
	return false
}

// warmState tells per language whether the project cache holds its caches.
func (p LangProbe) warmState(det model.Detection) map[string]bool {
	out := map[string]bool{}
	if !p.CacheWarm("") {
		return out
	}
	for _, l := range det.Langs() {
		pr, _ := model.ProfileByLang(p.Profiles, l)
		warm := true
		for _, dir := range pr.Caches {
			warm = warm && (l == "go" || p.CacheWarm(model.CacheName(dir)))
		}
		out[l] = warm
	}
	return out
}

// baseState collects the OB-13 verdicts; a language without one is absent.
func (p LangProbe) baseState(ctx context.Context, sha string, f LangFacts) map[string]model.LangBase {
	out := map[string]model.LangBase{}
	for _, l := range f.Det.Langs() {
		var b model.LangBase
		var ok bool
		pr, _ := model.ProfileByLang(p.Profiles, l)
		if l == "go" && p.GoBase != nil {
			b, ok = p.GoBase(sha)
		}
		if !ok && p.Base != nil {
			b, ok = p.Base(ctx, sha, pr, f.Mise)
		}
		if ok {
			out[l] = b
		}
	}
	return out
}

// usesPnpm is the pnpm fact of OB-9: a pnpm-lock.yaml anywhere, or a
// packageManager of pnpm in the package.json of the root or of a typescript root.
func (p LangProbe) usesPnpm(ctx context.Context, sha string, files []string, det model.Detection) bool {
	return p.usesManager(ctx, sha, files, det, pnpmManager, "pnpm-lock.yaml")
}

// usesBun is the bun fact of OB-9 and S1 (D-349): a bun.lock or bun.lockb
// anywhere, or a packageManager of bun in the package.json of the root or of a
// typescript root.
func (p LangProbe) usesBun(ctx context.Context, sha string, files []string, det model.Detection) bool {
	return p.usesManager(ctx, sha, files, det, bunManager, "bun.lock", "bun.lockb")
}

func (p LangProbe) usesManager(ctx context.Context, sha string, files []string, det model.Detection, manager *regexp.Regexp, locks ...string) bool {
	if len(lockfiles(files, locks...)) > 0 {
		return true
	}
	for _, pkg := range p.packageJSONs(ctx, sha, files, det) {
		if manager.MatchString(pkg.body) {
			return true
		}
	}
	return false
}

// lockfiles returns the files named like one of locks, at the root or below.
func lockfiles(files []string, locks ...string) []string {
	var out []string
	for _, f := range files {
		for _, l := range locks {
			if f == l || strings.HasSuffix(f, "/"+l) {
				out = append(out, f)
			}
		}
	}
	return out
}

type pkgJSON struct{ name, body string }

// packageJSONs reads the package.json of the root and of every typescript root.
func (p LangProbe) packageJSONs(ctx context.Context, sha string, files []string, det model.Detection) []pkgJSON {
	dirs := map[string]bool{".": true}
	for _, r := range det.RootsOf("typescript") {
		dirs[r.Dir] = true
	}
	var out []pkgJSON
	for dir := range dirs {
		name := path.Join(dir, "package.json")
		if !hasFile(files, name) {
			continue
		}
		if body, err := p.Tree.Blob(ctx, sha, name); err == nil {
			out = append(out, pkgJSON{name, body})
		}
	}
	return out
}

var requireRE = regexp.MustCompile(`(?m)^\s*require\b`)

var pnpmManager = regexp.MustCompile(`"packageManager"\s*:\s*"pnpm@`)

var bunManager = regexp.MustCompile(`"packageManager"\s*:\s*"bun@`)

var pmField = regexp.MustCompile(`"packageManager"\s*:\s*"([a-z]+)@`)

// unsupportedPM is the D-322 fact of OB-12: lockfiles of an unsupported
// manager anywhere, or a packageManager other than npm, pnpm or yarn in the
// package.json of the root or of a typescript root.
func (p LangProbe) unsupportedPM(ctx context.Context, sha string, files []string, det model.Detection) []string {
	// Lockfiles of package managers the dependency prepare (npm, pnpm, yarn, bun) cannot install with.
	out := lockfiles(files, "deno.lock")
	for _, pkg := range p.packageJSONs(ctx, sha, files, det) {
		if m := pmField.FindStringSubmatch(pkg.body); m != nil && m[1] != "npm" && m[1] != "pnpm" && m[1] != "yarn" && m[1] != "bun" {
			out = append(out, pkg.name+"（packageManager "+m[1]+"）")
		}
	}
	sort.Strings(out)
	return out
}
