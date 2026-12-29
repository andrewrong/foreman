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
	// package.json whose packageManager is pnpm (S1).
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
	// ToolchainErr is why mise could not resolve the declared tools to installed
	// versions ("" when it could).
	ToolchainErr string
}

// LangResults returns OB-9 and OB-18. tracking restricts it to
// OB-18 (tracking-only projects, onboarding.yaml).
func LangResults(f LangFacts, tracking bool) []ObResult {
	rs := []ObResult{detectResult(f)}
	if tracking {
		return rs
	}
	return append(rs, toolsResult(f))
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

// toolsResult is OB-9: the tools mise.toml declares resolve to installed
// versions. A tool a language needs but mise.toml lacks is S1's to report.
func toolsResult(f LangFacts) ObResult {
	r := ObResult{ID: "OB-9", Status: ObPass, Actor: "owner 合入 mise.toml 或在本机安装所声明的版本"}
	switch {
	case !f.HasMise:
		r.Detail = "仓库根目录没有 mise.toml（所需工具见 S1）"
	case f.ToolchainErr != "":
		r.Status, r.Detail = ObWarn, "声明的工具无法解析到已安装版本："+trunc(f.ToolchainErr, 200)
	default:
		r.Detail = "mise.toml 声明的工具都能解析到已安装版本"
	}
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
}

// Facts reads the default branch and fills LangFacts.
func (p LangProbe) Facts(ctx context.Context) (LangFacts, error) {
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

// usesPnpm is the pnpm fact of S1: a pnpm-lock.yaml anywhere, or a
// packageManager of pnpm in the package.json of the root or of a typescript root.
func (p LangProbe) usesPnpm(ctx context.Context, sha string, files []string, det model.Detection) bool {
	return p.usesManager(ctx, sha, files, det, pnpmManager, "pnpm-lock.yaml")
}

// usesBun is the bun fact of S1 (D-349): a bun.lock or bun.lockb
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
