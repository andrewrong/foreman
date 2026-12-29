package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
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
	if a.warmFailed.Load() == sha && !a.retryDue(sha, cfg.Clock) {
		return warmBad("skipped: warming %s already failed", sha[:12]), false
	}
	// D-687: one warm-up or trim of a project at a time (they share the warm-up's
	// directory and the cache), and nobody waits for it.
	if !a.cache.busy.CompareAndSwap(false, true) {
		return warmBad("skipped: another warm-up or trim of this project is running, try again later"), false
	}
	defer a.cache.busy.Store(false)
	if launch.WarmCurrent(a.CacheDir, sha) { // the one that just ended warmed it
		return recover.Check{Name: warmCheck, OK: true, Detail: "up to date at " + sha[:12]}, false
	}
	if !a.owner.enter() {
		return warmBad("skipped: the daemon is closing"), false
	}
	defer a.owner.leave()
	wctx, end := a.warmContext(ctx, cfg.Clock)
	defer end()
	warm := a.warm
	if a.warmFn != nil {
		warm = a.warmFn
	}
	c, err := warm(wctx, cfg, sha)
	switch {
	case c.OK:
		a.warmRetryAt.Store(0)
	case errors.Is(err, launch.ErrWarming): // another warm-up holds the cache: the head stays eligible
	case errors.Is(context.Cause(wctx), context.DeadlineExceeded):
		c.Detail = fmt.Sprintf("warming %s passed its time limit of %s, retried after %s: %s", sha[:12], warmLimit, warmRetryAfter, c.Detail)
		a.warmRetryAt.Store(cfg.Clock.Now().Add(warmRetryAfter).UnixNano())
		a.warmFailed.Store(sha)
	case wctx.Err() != nil: // shutdown says nothing about the head
	default:
		a.warmRetryAt.Store(0)
		a.warmFailed.Store(sha) // not retried until the head moves
	}
	return c, true
}

// A warm-up past warmLimit is cancelled, counts as failed and is tried again
// after warmRetryAfter (D-687; a cold one takes about five minutes).
const (
	warmLimit      = 30 * time.Minute
	warmRetryAfter = time.Hour
)

// retryDue: the warm-up of sha ran past its time limit and the pause is over.
func (a *Project) retryDue(sha string, clk clock.Clock) bool {
	at := a.warmRetryAt.Load()
	return at != 0 && a.warmFailed.Load() == sha && clk.Now().UnixNano() >= at
}

// warmContext bounds one warm-up by warmLimit and by the daemon's life.
func (a *Project) warmContext(ctx context.Context, clk clock.Clock) (context.Context, func()) {
	ctx, cancel := clock.WithTimeout(ctx, clk, warmLimit)
	if a.owner == nil {
		return ctx, cancel
	}
	stop := context.AfterFunc(a.owner.life, cancel)
	return ctx, func() { stop(); cancel() }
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

func (a *Project) warm(ctx context.Context, cfg Config, sha string) (recover.Check, error) {
	if err := a.WarmSrc.SyncFromMirror(ctx); err != nil {
		return warmBad("sync warm-up dir: %v", err), err
	}
	tmp, err := os.MkdirTemp(a.CacheDir, ".src-")
	if err != nil {
		return warmBad("%v", err), err
	}
	defer os.RemoveAll(tmp)
	src := filepath.Join(tmp, "src")
	if err := a.WarmSrc.ExportCheckout(ctx, sha, src); err != nil {
		return warmBad("checkout %s: %v", sha[:12], err), err
	}
	path, in := cfg.Path, a.checkEnv.Policy
	if cfg.Toolchain != nil {
		tc, err := cfg.Toolchain.Toolchain(ctx, src) // D-085: the checkout's mise.toml
		if err != nil {
			return warmBad("%v", err), err
		}
		if len(tc.Path) > 0 {
			path = strings.Join(tc.Path, ":") + ":" + path
		}
		in = in.WithToolchain(tc.Path, tc.Read).WithToolchainEnv(tc.Env)
	}
	langs := stagecheck.LangWarms(cfg.Profiles, src)
	_, noMod := os.Stat(filepath.Join(src, "go.mod"))
	if cmds := model.LintWarmCommands(a.l0, a.override); cmds != nil && noMod == nil { // D-656
		langs = append(langs, launch.LangWarm{Lang: model.LintCacheDir, Dir: ".", GoCaches: true, Commands: cmds,
			Caches: map[string]string{model.LintCacheEnv: model.LintCacheDir}})
	}
	res, err := launch.WarmCache(ctx, launch.Warm{Master: a.CacheDir, Src: src, Commit: sha, Path: path, Environ: cfg.Environ, Langs: langs,
		Sandbox: &launch.LangSandbox{Launcher: a.checkEnv.Launcher, Inputs: in}})
	if err != nil {
		return warmBad("%v", err), err
	}
	a.trimCache(cfg, nil)        // D-385: keep the cache under its cap after each warm
	if len(res.LangFailed) > 0 { // the Go cache is warm; a language that failed starts empty
		return recover.Check{Name: warmCheck, OK: true, Detail: "warmed at " + sha[:12] + "; language warm-up failed: " + strings.Join(res.LangFailed, "; ")}, nil
	}
	return recover.Check{Name: warmCheck, OK: true, Detail: "warmed at " + sha[:12]}, nil
}
