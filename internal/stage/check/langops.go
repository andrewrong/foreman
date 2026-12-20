package check

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/andrewrong/foreman/internal/sandbox/launch"
	"github.com/andrewrong/foreman/internal/spec/model"
)

// LangWarms derives the warm-up of every non-go root of the checkout src
// (D-135): the profile's warm commands with {pm} and {root} expanded, and the
// caches its profile declares. Go keeps its own steps (launch.WarmCache).
func LangWarms(ps []model.Profile, src string) []launch.LangWarm {
	files, err := launch.TreeFiles(src)
	if err != nil {
		return nil
	}
	attrs, _ := os.ReadFile(filepath.Join(src, ".gitattributes"))
	var out []launch.LangWarm
	for _, r := range model.Detect(ps, files, string(attrs)).Roots {
		p, ok := model.ProfileByLang(ps, r.Lang)
		if !ok || r.Lang == "go" || len(p.Warm) == 0 {
			continue
		}
		sub := strings.NewReplacer(model.PlaceholderPM, launch.PackageManager(src, r.Dir), model.PlaceholderRoot, r.Dir)
		lw := launch.LangWarm{Lang: r.Lang, Dir: r.Dir, Caches: map[string]string{}}
		for v, dir := range p.Caches {
			lw.Caches[v] = model.CacheName(dir)
		}
		for _, argv := range p.Warm {
			var c []string
			for _, a := range argv {
				c = append(c, sub.Replace(a))
			}
			exists := func(f string) bool { _, err := os.Stat(filepath.Join(src, f)); return err == nil }
			lw.Commands = append(lw.Commands, model.BunNative(model.NpmNative(c, r.Dir, exists))) // D-359
		}
		if len(p.Fetch) > 0 && launch.PackageManager(src, r.Dir) == "pnpm" { // D-549: only pnpm fetch runs no dependency code
			for _, argv := range p.Fetch {
				lw.Fetch = append(lw.Fetch, slices.Clone(argv))
			}
		}
		out = append(out, lw)
	}
	return out
}

// BaseRequest is the OB-13 run of one language.
type BaseRequest struct {
	Head string
	// Home is FOREMAN_HOME and Project the project's name; the run's files go
	// to HealthRunDir(Home, Project, language).
	Home, Project string
	Profile       model.Profile
	// Others are the project's other language profiles: their roots are only
	// prepared (before Profile's commands), so a command of Profile that builds
	// one of them finds its installed dependencies (task 375).
	Others   []model.Profile
	Override map[string]model.ProfileOverride
	// Mise are the tools mise.toml declares.
	Mise map[string]bool
}

// BaseLang runs the whole-project L0 of one non-go language on a clean checkout
// of req.Head, in the check stage's sandbox at low priority, and says what
// happened. A language whose tools mise.toml does not declare is not run (the
// step L0 skips it the same way), which is not a pass.
func BaseLang(ctx context.Context, env Env, req BaseRequest) model.LangBase {
	env = env.withScanner()
	p := req.Profile
	if o := req.Override[p.Lang]; o.L0 == nil && o.Full == nil {
		for _, t := range p.Tools {
			if !req.Mise[t] {
				return model.LangBase{Detail: "未运行：mise.toml 未声明 " + t}
			}
		}
	}
	if err := env.Integ.SyncFromMirror(ctx); err != nil {
		return model.LangBase{Detail: "未能运行：" + err.Error()}
	}
	dir, err := HealthRunDir(req.Home, req.Project, p.Lang)
	if err != nil {
		return model.LangBase{Detail: "未能运行：" + err.Error()}
	}
	h, err := RunHealth(ctx, env, HealthRequest{RunID: "hc", Head: req.Head, RunDir: dir,
		Profiles: append([]model.Profile{p}, req.Others...), OnlyLang: p.Lang, Override: req.Override})
	switch {
	case err != nil:
		return model.LangBase{Detail: "未能运行：" + err.Error()}
	case h.OK:
		return model.LangBase{OK: true, Detail: fmt.Sprintf("在 %.12s 通过", req.Head)}
	}
	detail := strings.TrimSpace(strings.Join(h.Command, " ") + " " + h.Detail)
	if tail := lastLines(h.LogTail, baseTailLines); tail != "" {
		detail += "\n" + tail // D-350: the exit code and the output, not only the argv
	}
	return model.LangBase{Detail: detail}
}

// HealthRunDir is the run directory of a health check (lang "") or of the base
// run of one language of a project. It is the short directory under /tmp that
// launch.EnsureShortTmp makes for the logical path <home>/health/<project>[/<lang>]
// (RunTmp is a unix socket path, limited to 70 bytes after symlinks, so a path
// built from the home and the names cannot be used): its length does not depend
// on the home, project or language, and each (project, lang) has its own.
func HealthRunDir(home, project, lang string) (string, error) {
	logical := filepath.Join(home, "health", project)
	if lang != "" {
		logical = filepath.Join(logical, lang)
	}
	return launch.EnsureShortTmp("hl", logical)
}

// baseTailLines bounds the output a failed base run carries into OB-13.
const baseTailLines = 20

func lastLines(s string, n int) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.TrimSpace(strings.Join(lines, "\n"))
}
