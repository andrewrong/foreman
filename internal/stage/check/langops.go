package check

import (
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

// HealthRunDir is the run directory of a health check (lang "") or of a named
// second run of a project (the onboarding rehearsal). It is the short directory under /tmp that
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
