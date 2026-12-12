package app

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/andrewrong/foreman/internal/pipeline/recover"
	"github.com/andrewrong/foreman/internal/sandbox/launch"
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
	res, err := launch.WarmCache(ctx, launch.Warm{Master: a.CacheDir, Src: src, Commit: sha, Path: path, Environ: cfg.Environ, Langs: stagecheck.LangWarms(cfg.Profiles, src),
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
