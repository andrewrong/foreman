package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/harness/api"
	"github.com/andrewrong/foreman/internal/privguard"
	"github.com/andrewrong/foreman/internal/report/runrecord"
	"github.com/andrewrong/foreman/internal/resource/gate"
	"github.com/andrewrong/foreman/internal/sandbox/launch"
	"github.com/andrewrong/foreman/internal/sandbox/policy"
	ctxmd "github.com/andrewrong/foreman/internal/stage/context"
	"github.com/andrewrong/foreman/prompts"
)

// The harness-backed runrecord.Noter (D-206): one short session of the
// cheapest model per anomaly kind, over the anomalous records only. The model
// only proposes; its output is one text file the recorder clips and stores.
// Any failure is an error the recorder logs and retries later, and never
// reaches the digest.

const (
	noterDefaultModel = "haiku" // skills.yaml: the default of the role
	noterTimeout      = 5 * time.Minute
	noterMaxTurns     = 5
	noterFile         = "note.md"
	noterMaxBytes     = 4096
)

// harnessNoter implements runrecord.Noter through internal/harness.
type harnessNoter struct {
	launcher   launch.Launcher
	newAdapter func(role api.Role, lease *gate.Lease) (api.Adapter, error)
	runExtra   func(role api.Role, stepID string) map[string]string
	gate       *gate.Gate
	policy     policy.Inputs
	toolchain  launch.ToolchainSource
	halted     func() bool
	clk        clock.Clock
	logf       func(format string, args ...any) // WARN
	log        *slog.Logger                     // INFO for normal events; may be nil
	dir        string                           // parent of the per-call run directories
	project    string
	model      string
	seq        atomic.Int64
}

// newHarnessNoter builds the Noter of the daemon from the pieces wire made.
func (a *App) newHarnessNoter(cfg Config, sh shared, in policy.Inputs) *harnessNoter {
	model := cfg.Models["noter"]
	if model == "" {
		model = noterDefaultModel
	}
	return &harnessNoter{launcher: sh.launcher, newAdapter: sh.newAdapter, runExtra: sh.runExtra, gate: a.Gate, policy: in,
		toolchain: cfg.Toolchain, halted: a.holdSessions(cfg), clk: cfg.Clock, logf: cfg.Logf, log: cfg.Log,
		dir: filepath.Join(cfg.Home, "noter"), project: cfg.Project, model: model}
}

// Note implements runrecord.Noter.
func (n *harnessNoter) Note(ctx context.Context, kind string, facts []runrecord.Fact) (string, error) {
	if len(facts) == 0 {
		return "", errors.New("no records to note")
	}
	if n.halted != nil && n.halted() {
		return "", errors.New("sessions are halted")
	}
	dec, err := n.gate.Acquire(ctx, gate.Demand{
		Items:    []gate.Item{{Resource: "local/slots/session", Amount: 1}},
		Priority: gate.P3, // the owner's work comes first
		Caller:   gate.Caller{Project: n.project, Stage: string(api.RoleNoter), Role: string(api.RoleNoter)},
	})
	if err != nil {
		return "", err
	}
	if !dec.Allowed() {
		return "", errors.New("no session slot is free")
	}
	defer func() {
		if _, serr := dec.Lease.Settle(ctx, nil); serr != nil && !errors.Is(serr, gate.ErrClosed) && n.logf != nil {
			n.logf("run notes: settle lease: %v", serr)
		}
	}()
	return n.session(ctx, dec.Lease, kind, facts)
}

func (n *harnessNoter) session(ctx context.Context, lease *gate.Lease, kind string, facts []runrecord.Fact) (string, error) {
	ad, err := n.newAdapter(api.RoleNoter, lease)
	if err != nil {
		return "", err
	}
	id := "n" + strconv.FormatInt(n.clk.Now().Unix(), 36) + strconv.FormatInt(n.seq.Add(1), 10) // short: it names the sandbox TMPDIR
	runDir := filepath.Join(n.dir, id)
	defer func() {
		_ = launch.RemoveShortTmp(id, runDir)
		_ = os.RemoveAll(runDir)
	}()
	env := ctxmd.Env{Launcher: n.launcher, Adapter: ad, Policy: n.policy, Toolchain: n.toolchain, Timeout: noterTimeout, MaxTurns: noterMaxTurns}
	req := ctxmd.Request{RunID: id, StepID: "noter", Role: api.RoleNoter, Model: n.model, RunDir: runDir, SessionRepo: runDir,
		Context: noterContext(kind, facts), Prompt: prompts.Role("noter"), Extra: n.runExtra(api.RoleNoter, "noter")}
	res, err := env.RunSession(ctx, req)
	if err != nil {
		return "", err
	}
	raw, ev := env.CollectRaw(req, &res.Exit, false, noterFile)
	if ev.Usage.Known {
		n.noteCost(kind, len(facts), ev.Usage.CostUSD)
	}
	if raw == nil {
		return "", fmt.Errorf("the noter session left no note: %s", ev.Detail)
	}
	if len(raw) > noterMaxBytes {
		raw = raw[:noterMaxBytes]
	}
	text := strings.TrimSpace(privguard.Redact(strings.ToValidUTF8(string(raw), "")))
	if text == "" {
		return "", errors.New("the noter session wrote an empty note")
	}
	return text, nil
}

// noteCost logs the cost of one noter session. It is a normal event (D-257),
// so it goes to INFO; logf is WARN-only and is kept for the no-logger case.
func (n *harnessNoter) noteCost(kind string, records int, costUSD float64) {
	msg := fmt.Sprintf("run notes: %s over %d records cost $%.4f", kind, records, costUSD)
	switch {
	case n.log != nil:
		n.log.Info(msg)
	case n.logf != nil:
		n.logf("%s", msg)
	}
}

// noterContext is context.md: the anomaly kind and the numbers of the flagged
// records, nothing else.
func noterContext(kind string, facts []runrecord.Fact) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# Anomalous run records\n\nAnomaly kind: %s\n\n", kind)
	b.WriteString("| requirement | outcome | total seconds | retries | first CI | owner interventions | cost USD |\n|---|---|---|---|---|---|---|\n")
	for _, f := range facts {
		fmt.Fprintf(&b, "| %s | %s | %d | %d | %s | %d | %.2f |\n", f.Req, f.Outcome, f.TotalSeconds, f.Retries, f.FirstCI, f.Interventions, f.CostUSD)
	}
	return b.String()
}
