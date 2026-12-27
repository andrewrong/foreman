package app

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/andrewrong/foreman/internal/pipeline/recover"
	"github.com/andrewrong/foreman/internal/sandbox/launch"
	"github.com/andrewrong/foreman/internal/spec/model"
	stagecheck "github.com/andrewrong/foreman/internal/stage/check"
)

const warmCheck = "cache-warm"

func warmBad(format string, args ...any) recover.Check {
	return recover.Check{Name: warmCheck, Detail: fmt.Sprintf(format, args...)}
}

func (a *Project) warmIfAdvanced(ctx context.Context, cfg Config) (recover.Check, bool) {
	def, err := a.Mirror.TargetBranch(ctx)
	if err != nil {
		return warmBad("default branch: %v", err), true
	}
	sha, err := a.Mirror.BranchSHA(ctx, def)
	if err != nil {
		return warmBad("%v", err), true
	}
	a.refreshToolReport(ctx, cfg, sha)
	if launch.WarmCurrent(a.CacheDir, sha) {
		return recover.Check{Name: warmCheck, OK: true, Detail: "up to date at " + sha[:12]}, false
	}
	if a.warmFailed.Load() == sha {
		return warmBad("skipped: warming %s already failed", sha[:12]), false
	}
	warm := a.warm
	if a.warmFn != nil {
		warm = a.warmFn
	}
	c := warm(ctx, cfg, sha)
	if !c.OK {
		a.warmFailed.Store(sha) // not retried until the head moves
	}
	return c, true
}

// warmForRehearsal is the cache warm-up of the onboarding rehearsal (D-484):
// the rehearsal's L0 reads the project cache, so it is warmed at the default
// branch head first rather than left to the daemon's next head move. A head
// whose warm-up failed before is tried again (the cause, such as a tool the
// toolchain file declares not being installed yet, may be fixed since), and a
// warm-up that fails now is returned with its reason.
func (a *Project) warmForRehearsal(ctx context.Context, cfg Config) error {
	a.warmFailed.Store("")
	if c, _ := a.warmIfAdvanced(ctx, cfg); !c.OK {
		return fmt.Errorf("缓存预热失败，演练无法进行：%s", c.Detail)
	}
	return nil
}

func (a *Project) warm(ctx context.Context, cfg Config, sha string) recover.Check {
	if err := a.Integ.SyncFromMirror(ctx); err != nil {
		return warmBad("sync integration dir: %v", err)
	}
	tmp, err := os.MkdirTemp(a.CacheDir, ".src-")
	if err != nil {
		return warmBad("%v", err)
	}
	defer os.RemoveAll(tmp)
	src := filepath.Join(tmp, "src")
	if err := a.Integ.ExportCheckout(ctx, sha, src); err != nil {
		return warmBad("checkout %s: %v", sha[:12], err)
	}
	path, in := cfg.Path, a.checkEnv.Policy
	if cfg.Toolchain != nil {
		tc, err := cfg.Toolchain.Toolchain(ctx, src) // D-085: the checkout's mise.toml
		if err != nil {
			return warmBad("%v", err)
		}
		if len(tc.Path) > 0 {
			path = strings.Join(tc.Path, ":") + ":" + path
		}
		in = in.WithToolchain(tc.Path, tc.Read).WithToolchainEnv(tc.Env)
	}
	langs := stagecheck.LangWarms(cfg.Profiles, src)
	_, noMod := os.Stat(filepath.Join(src, "go.mod"))
	if cmds := model.LintWarmCommands(cfg.L0, cfg.Profile); cmds != nil && noMod == nil { // D-656
		langs = append(langs, launch.LangWarm{Lang: model.LintCacheDir, Dir: ".", GoCaches: true, Commands: cmds,
			Caches: map[string]string{model.LintCacheEnv: model.LintCacheDir}})
	}
	res, err := launch.WarmCache(ctx, launch.Warm{Master: a.CacheDir, Src: src, Commit: sha, Path: path, Environ: cfg.Environ, Langs: langs,
		Sandbox: &launch.LangSandbox{Launcher: a.checkEnv.Launcher, Inputs: in}})
	if err != nil {
		return warmBad("%v", err)
	}
	a.trimCache(cfg, nil)        // D-385: keep the cache under its cap after each warm
	if len(res.LangFailed) > 0 { // the Go cache is warm; a language that failed starts empty (OB-12)
		return recover.Check{Name: warmCheck, OK: true, Detail: "warmed at " + sha[:12] + "; language warm-up failed: " + strings.Join(res.LangFailed, "; ")}
	}
	return recover.Check{Name: warmCheck, OK: true, Detail: "warmed at " + sha[:12]}
}
