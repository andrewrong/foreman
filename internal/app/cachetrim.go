package app

import (
	"context"
	"fmt"
	"io"
	"sync/atomic"
	"time"

	"github.com/andrewrong/foreman/internal/sandbox/cachecap"
)

// Cache trims run after each warm and once a day (D-385). A run that found the
// live version leased by a session is tried again after cacheTrimRetry.
const (
	cacheTrimEvery = 24 * time.Hour
	cacheTrimRetry = time.Hour
)

// cacheTrim is the cache state of one project: busy while it is warmed or
// trimmed (D-687: a trim would delete what a warm-up has built and not yet
// recorded; whoever finds it busy leaves, nobody waits), and the last trim
// report for `foreman status`.
type cacheTrim struct {
	busy atomic.Bool
	last atomic.Pointer[cachecap.Report]
}

// trimCache trims the warm cache of p and logs one line. The caller holds
// p.cache.busy.
func (p *Project) trimCache(cfg Config, out io.Writer) cachecap.Report {
	rep := cachecap.Trim(p.CacheDir, cachecap.Options{CapBytes: cfg.CacheCapBytes, Now: cfg.Clock.Now()})
	p.cache.last.Store(&rep)
	line := rep.Line(p.ProjectID)
	switch {
	case cfg.Log != nil:
		cfg.Log.Info(line, "project", p.ProjectID, "before", rep.Before, "after", rep.After, "files", rep.Files, "dirs", rep.Dirs)
	case out != nil:
		fmt.Fprintln(out, line)
	case cfg.Logf != nil:
		cfg.Logf("%s", line)
	}
	return rep
}

// startCacheTrim trims every served project's cache in the background when the
// day is up. It rides the loop's tick but never blocks it: a walk over a
// multi-gigabyte cache would stop /health.
func (a *App) startCacheTrim(ctx context.Context, cfg Config, out io.Writer) {
	now := cfg.Clock.Now()
	// The startup warm-up goes first (D-241): a trim holding a cache would make it skip that project.
	if a.warming() || now.UnixNano() < a.cacheNext.Load() || !a.cacheBusy.CompareAndSwap(false, true) {
		return
	}
	a.healthWG.Add(1)
	go func() {
		defer a.healthWG.Done()
		defer a.cacheBusy.Store(false)
		next := now.Add(cacheTrimEvery)
		for _, p := range a.Projects {
			if ctx.Err() != nil {
				return
			}
			if !p.cache.busy.CompareAndSwap(false, true) { // being warmed
				next = now.Add(cacheTrimRetry)
				continue
			}
			if rep := p.trimCache(cfg, out); rep.Skipped != "" {
				next = now.Add(cacheTrimRetry)
			}
			p.cache.busy.Store(false)
		}
		a.cacheNext.Store(next.UnixNano())
	}()
}

// CacheLines is the cache section of `foreman status`: one line per project
// whose cache has been measured (sizes come from the last trim, not a new walk).
func (a *App) CacheLines() []string {
	var out []string
	for _, p := range a.Projects {
		rep := p.cache.last.Load()
		if rep == nil {
			continue
		}
		line := fmt.Sprintf("%s  %s", p.ProjectID, gib(rep.Total))
		if rep.Files+rep.Dirs > 0 {
			line += fmt.Sprintf("（刚修剪，缓存项 %d、旧目录 %d）", rep.Files, rep.Dirs)
		}
		out = append(out, line)
	}
	return out
}

func gib(n int64) string { return fmt.Sprintf("%.1f GiB", float64(n)/(1<<30)) }
