package cpubudget

import (
	"context"
	"log/slog"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
)

// NiceLevel is the niceness every budgeted command runs at.
const NiceLevel = 10

// Weight is how many slots a run needs.
type Weight int

const (
	Auto   Weight = iota // decided from the command and the recorded times
	Light                // no slot, still nice
	Medium               // Config.MediumSlots
	Heavy                // Config.HeavySlots
)

// ParseWeight reads "auto", "light", "medium" or "heavy".
func ParseWeight(s string) (Weight, bool) {
	w, ok := map[string]Weight{"auto": Auto, "light": Light, "medium": Medium, "heavy": Heavy}[s]
	return w, ok
}

// ForGates is Default, or nil (no budget) when FOREMAN_CPU_OFF is set: tests
// use that so the ship gates do not wait on the load of the machine they run on.
func ForGates(clk clock.Clock) *Budget {
	if os.Getenv("FOREMAN_CPU_OFF") != "" {
		return nil
	}
	return Default(clk)
}

// Default returns the budget every window shares: FOREMAN_CPU_DIR (default a
// per-user directory under /tmp, the same for all windows whatever their
// TMPDIR) and FOREMAN_CPU_RESERVE (cores kept for the owner).
func Default(clk clock.Clock) *Budget {
	b := &Budget{Dir: os.Getenv("FOREMAN_CPU_DIR"), Clock: clk, Config: DefaultConfig()}
	if b.Dir == "" {
		b.Dir = "/tmp/foreman-cpu-" + strconv.Itoa(os.Getuid())
	}
	if v, err := strconv.Atoi(os.Getenv("FOREMAN_CPU_RESERVE")); err == nil && v >= 0 {
		b.Config.Reserve = v
	}
	return b
}

// Job is a prepared command: the slots it holds and what to record when done.
type Job struct {
	b     *Budget
	lease *Lease
	start time.Time
	pkgs  []string
	test  bool
	cmd   *exec.Cmd
}

// Release closes the launcher's copy of the slots (the started child keeps its
// own until it exits, so a command whose launcher dies still counts).
func (j *Job) Release() { j.lease.Release() }

// Done is called when the command has ended. It frees the slots, also from
// processes the command left behind with the files still open, and, after a successful go test of one package, records
// its wall and CPU time so the next run is weighed by it.
func (j *Job) Done() {
	defer j.lease.unlock()
	if !j.test || len(j.pkgs) != 1 || j.cmd == nil || j.cmd.ProcessState == nil || !j.cmd.ProcessState.Success() {
		return
	}
	wall := j.b.Clock.Now().Sub(j.start)
	ps := j.cmd.ProcessState
	j.b.record(j.pkgs[0], wall, ps.UserTime()+ps.SystemTime())
}

// Prepare weighs cmd, waits for its slots and rewrites it to run under nice with
// GOMAXPROCS, FOREMAN_CPU_SHARE (D-730) and go -p fitted to the slots; the slot files ride along as
// ExtraFiles. Call it after cmd.Env is final and before Start, then Release the
// job after Start (or Done after Wait). A slot directory that cannot be used
// logs a warning and the command runs unbudgeted; only ctx ending is an error.
func (b *Budget) Prepare(ctx context.Context, cmd *exec.Cmd, w Weight) (*Job, error) {
	cfg := b.cfg()
	pc := parseGo(cmd)
	if w == Auto {
		w = b.classify(pc, cfg)
	}
	slots := map[Weight]int{Light: 0, Medium: cfg.MediumSlots, Heavy: cfg.HeavySlots}[w]
	lease, err := b.Acquire(ctx, slots)
	if err != nil {
		if ctx.Err() != nil {
			return nil, err
		}
		slog.Warn("cpu budget unavailable; running unbudgeted", "dir", b.Dir, "err", err)
		lease = &Lease{}
	}
	procs := slots
	if slots == 0 {
		procs = cfg.LightProcs
	}
	if pc.sub == "test" || pc.sub == "vet" || pc.sub == "build" {
		insertP(cmd, min(procs, pc.count(procs)))
	}
	if !slices.ContainsFunc(cmdEnv(cmd), func(kv string) bool { return strings.HasPrefix(kv, "GOMAXPROCS=") }) {
		cmd.Env = append(cmdEnv(cmd), "GOMAXPROCS="+strconv.Itoa(max(1, procs)))
	}
	shareCPU(cmd, procs)
	if np, err := exec.LookPath("nice"); err == nil {
		cmd.Args = append([]string{"nice", "-n", strconv.Itoa(NiceLevel), cmd.Path}, cmd.Args[1:]...)
		cmd.Path = np
	}
	cmd.ExtraFiles = append(cmd.ExtraFiles, lease.files...)
	j := &Job{b: b, lease: lease, start: b.Clock.Now(), cmd: cmd}
	if pc.sub == "test" {
		j.test, j.pkgs = true, pc.pkgs
	}
	return j, nil
}

func cmdEnv(cmd *exec.Cmd) []string {
	if cmd.Env == nil {
		return os.Environ()
	}
	return cmd.Env
}

// shareCPU sets FOREMAN_CPU_SHARE (D-730) to the granted procs, no higher than
// an inherited GOMAXPROCS; a share an outer foreman layer set is kept.
func shareCPU(cmd *exec.Cmd, procs int) {
	env := cmdEnv(cmd)
	share := max(1, procs)
	for _, kv := range env {
		name, v, _ := strings.Cut(kv, "=")
		if name == "FOREMAN_CPU_SHARE" {
			return
		}
		if n, err := strconv.Atoi(v); name == "GOMAXPROCS" && err == nil && n > 0 {
			share = min(share, n)
		}
	}
	cmd.Env = append(env, "FOREMAN_CPU_SHARE="+strconv.Itoa(share))
}

// insertP adds "-p n" after the go sub-command unless the command sets -p.
func insertP(cmd *exec.Cmd, n int) {
	for _, a := range cmd.Args[1:] {
		if a == "-p" || strings.HasPrefix(a, "-p=") {
			return
		}
	}
	args := slices.Clone(cmd.Args[:2])
	args = append(args, "-p", strconv.Itoa(n))
	cmd.Args = append(args, cmd.Args[2:]...)
}

type goCmd struct {
	sub  string
	pkgs []string // cleaned package arguments
	pg   bool     // built with -tags pg
	raw  []string // package arguments as written
}

// valueFlag reports whether the go flag takes a separate value argument.
func valueFlag(f string) bool {
	switch f {
	case "-run", "-tags", "-timeout", "-p", "-count", "-bench", "-cpu", "-o", "-coverprofile", "-ldflags", "-gcflags", "-skip", "-vet", "-mod", "-parallel", "-shuffle", "-benchtime", "-covermode", "-coverpkg", "-cpuprofile", "-memprofile", "-trace", "-outputdir", "-asmflags", "-C":
		return true
	}
	return false
}

// parseGo reads the sub-command, tags and package arguments of a go command; a
// command that is not go gives the zero value.
func parseGo(cmd *exec.Cmd) goCmd {
	var g goCmd
	if len(cmd.Args) < 2 || filepath.Base(cmd.Args[0]) != "go" {
		return g
	}
	g.sub = cmd.Args[1]
	args := cmd.Args[2:]
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "-args":
			return g
		case strings.HasPrefix(a, "-"):
			name, val, hasVal := strings.Cut(a, "=")
			if !hasVal && valueFlag(name) && i+1 < len(args) {
				i++
				val = args[i]
			}
			if name == "-tags" {
				g.pg = slices.Contains(strings.FieldsFunc(val, func(r rune) bool { return r == ',' || r == ' ' }), "pg")
			}
		default:
			g.raw = append(g.raw, a)
			g.pkgs = append(g.pkgs, path.Clean(a))
		}
	}
	return g
}

// count is the number of packages the command names, or unknown when a pattern
// or no package is given.
func (g goCmd) count(unknown int) int {
	if len(g.raw) == 0 || slices.ContainsFunc(g.raw, func(p string) bool { return strings.Contains(p, "...") }) {
		return unknown
	}
	return len(g.raw)
}

// classify weighs a go command (anything else is medium).
func (b *Budget) classify(g goCmd, cfg Config) Weight {
	if g.sub != "test" && g.sub != "vet" && g.sub != "build" {
		return Medium
	}
	if g.pg {
		return Heavy
	}
	for _, p := range g.raw {
		if p == "./..." || p == "..." || strings.Contains(p, "/e2e") ||
			(strings.Contains(p, "...") && strings.Contains(p, "internal/app")) {
			return Heavy
		}
		if strings.Contains(p, "...") {
			return Medium
		}
	}
	if len(g.pkgs) != 1 {
		return Medium
	}
	st, ok := b.recorded(g.pkgs[0])
	if !ok {
		return Medium
	}
	eff := max(st.Wall, st.CPU/2)
	switch {
	case eff < cfg.LightWall:
		return Light
	case eff >= cfg.HeavyWall:
		return Heavy
	}
	return Medium
}
