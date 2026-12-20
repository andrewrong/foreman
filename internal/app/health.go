package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"github.com/andrewrong/foreman/internal/app/stages"
	"io"
	"strings"

	"github.com/andrewrong/foreman/internal/pipeline/state"
	"github.com/andrewrong/foreman/internal/sandbox/launch"
	stagecheck "github.com/andrewrong/foreman/internal/stage/check"
)

// healthRunID is the Run id of every health check. The short TMPDIR's tag
// comes from the run directory (health/<project>), so one short id serves all
// projects and stays within the 32-byte TMPDIR limit (D-102).
const healthRunID = "hc"

// HealthLines are the projects' health and preflight status lines, for
// `foreman status` (D-384: every project has a preflight line, pass or fail).
func (a *App) HealthLines() []string {
	var out []string
	for _, p := range a.Projects {
		if p.health != nil {
			out = append(out, p.health.PreflightLines()...)
		}
	}
	if a.Stores != nil { // D-454: how the hand-offs were routed and settled
		if l, err := state.HandoffLine(context.Background(), a.Stores.Work); err == nil && l != "" {
			out = append(out, l)
		}
	}
	return out
}

// HealthTick starts at most one project health check (D-104), and only when
// no session and no L0 run is active (for a project whose last check failed
// and paused it: none of its own, D-552); otherwise a later tick retries. It
// reports whether a check ran; a project whose check cannot be made is passed
// over for the next due one, so it cannot starve the rest. A failing check is logged to out and gates the
// project's code steps; an environment failure also leaves a main-window note
// and one owner FYI (D-384).
func (a *App) HealthTick(ctx context.Context, out io.Writer) bool {
	if a.breaker != nil && a.breaker.Halted() {
		return false // a health check is an L0 run (D-110 1)
	}
	for _, p := range a.Projects {
		if p.health == nil {
			continue
		}
		sha, due, err := p.health.Due(ctx)
		if err != nil {
			a.say(out, fmt.Sprintf("health %s: %v", p.ProjectID, err), "project", p.ProjectID, "error", err.Error())
			continue
		}
		if !due {
			continue
		}
		// D-552: a paused project's recheck waits only for its own Runs, so a
		// busy neighbour cannot keep it paused; a blocked project is passed over
		// and does not hide the due projects after it.
		idle, err := a.Sched.Idle(ctx)
		if !p.health.Open() {
			idle, err = a.Sched.IdleFor(ctx, p.ProjectID)
		}
		if err != nil || !idle {
			continue
		}
		rec, err := p.health.Check(ctx, sha)
		switch {
		case err != nil:
			// No verdict could be made (e.g. toolchain missing): this project must
			// not consume the tick's slot, so the next due project is tried.
			a.say(out, fmt.Sprintf("health %s: check of %s not made: %v", p.ProjectID, short12(sha), err), "project", p.ProjectID, "head", sha, "error", err.Error())
			continue
		case rec.OK:
			a.say(out, fmt.Sprintf("health %s: ok at %s", p.ProjectID, short12(sha)), "project", p.ProjectID, "head", sha, "ok", true)
		default:
			a.say(out, fmt.Sprintf("health %s: FAILED at %s: %s\n%s", p.ProjectID, short12(sha), strings.Join(rec.Command, " "), rec.LogTail),
				"project", p.ProjectID, "head", sha, "ok", false, "command", strings.Join(rec.Command, " "))
		}
		return true
	}
	return false
}

// startHealth runs HealthTick in the background (an L0 run takes minutes and
// must not stall the heartbeat); at most one runs at a time. ctx is the
// daemon's own: shutdown cancels the check and nothing is recorded.
func (a *App) startHealth(ctx context.Context, out io.Writer) {
	if !a.healthBusy.CompareAndSwap(false, true) {
		return
	}
	a.healthWG.Add(1)
	go func() {
		defer a.healthWG.Done()
		defer a.healthBusy.Store(false)
		a.HealthTick(ctx, out)
	}()
}

func short12(sha string) string {
	if len(sha) > 12 {
		return sha[:12]
	}
	return sha
}

// newHealthRunner builds the run function of a project: the check stage's
// sandbox environment, a clean checkout of the head in the short run directory
// of <home>/health/<project> (stagecheck.HealthRunDir).
func newHealthRunner(home, project string, p *Project, c stages.Check) func(context.Context, string) (stagecheck.Health, error) {
	return healthRunnerAt(home, project, p, c, healthRunID, "")
}

// rehearsalRunID and rehearsalRunLang give the onboarding rehearsal its own run
// directory (D-464): it runs the same L0 as the health check, in the same
// sandbox and access settings, but may overlap a health tick.
const (
	rehearsalRunID   = "rh"
	rehearsalRunLang = "rehearse"
)

// healthRunnerAt is newHealthRunner over the run directory of lang with run id
// runID.
func healthRunnerAt(home, project string, p *Project, c stages.Check, runID, lang string) func(context.Context, string) (stagecheck.Health, error) {
	return func(ctx context.Context, sha string) (stagecheck.Health, error) {
		if err := p.Integ.SyncFromMirror(ctx); err != nil {
			return stagecheck.Health{}, fmt.Errorf("sync integration dir: %w", err)
		}
		dir, err := stagecheck.HealthRunDir(home, project, lang)
		if err != nil {
			return stagecheck.Health{}, err
		}
		return stagecheck.RunHealth(ctx, c.Env(), stagecheck.HealthRequest{RunID: runID, Head: sha, RunDir: dir, Probe: true, Commands: c.L0,
			Profiles: c.Profiles, Override: c.Override}) // the same languages and [[ci]] commands as the check stage (D-135, D-167)
	}
}

// readyHead is projectHealth.head over the mirror: the default branch head
// once the cache warm-up of that head is over (D-088), whatever its outcome.
func (p *Project) readyHead(ctx context.Context) (string, bool, error) {
	def, err := p.Mirror.TargetBranch(ctx)
	if err != nil {
		return "", false, err
	}
	sha, err := p.Mirror.BranchSHA(ctx, def)
	if err != nil {
		return "", false, err
	}
	return sha, launch.WarmCurrent(p.CacheDir, sha) || p.warmFailed.Load() == sha, nil
}

// toolchainFiles are the files whose change can break a project's toolchain:
// the mise config and the dependency lock files (D-384).
func toolchainFiles() []string {
	return []string{"mise.toml", ".mise.toml", ".tool-versions", "package-lock.json", "pnpm-lock.yaml", "yarn.lock", "uv.lock", "poetry.lock", "Cargo.lock"}
}

// toolchainAt hashes toolchainFiles at sha; a missing file counts as empty.
func (p *Project) toolchainAt(ctx context.Context, sha string) string {
	h := sha256.New()
	for _, f := range toolchainFiles() {
		body, err := p.Mirror.Blob(ctx, sha, f)
		if err != nil {
			body = ""
		}
		fmt.Fprintf(h, "%s\x00%d\x00%s\x00", f, len(body), body)
	}
	return hex.EncodeToString(h.Sum(nil)[:8])
}
