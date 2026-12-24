package verify

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/ops"
	"github.com/andrewrong/foreman/internal/privguard"
	"github.com/andrewrong/foreman/internal/shorttmp"
)

// Options are the flags of foreman verify.
type Options struct {
	Dir  string // any directory inside the repository
	Base string // overrides ops.toml's base
	Full bool   // print the whole log
	Plan bool   // print the plan, run nothing
	Clk  clock.Clock
}

// result is one finished step.
type result struct {
	name string
	ok   bool
	skip string // why it did not run
	out  string
	took time.Duration
}

// Run is foreman verify; the return value is the exit code (0 pass, 1 a step
// failed, 2 usage or configuration error).
func Run(ctx context.Context, o Options, stdout, stderr io.Writer) int {
	repo, err := ops.Locate(ctx, o.Dir)
	if err != nil {
		fmt.Fprintf(stderr, "foreman verify: %v\n", err)
		return 2
	}
	cfg, err := ops.Load(repo.Root)
	if err != nil {
		fmt.Fprintf(stderr, "foreman verify: %v\n", err)
		return 2
	}
	if o.Base != "" {
		cfg.Base = o.Base
	}
	mb, err := repo.MergeBase(ctx, cfg.Base)
	if err != nil {
		fmt.Fprintf(stderr, "foreman verify: %v\n", err)
		return 2
	}
	changed, err := repo.ChangedFiles(ctx, mb)
	if err != nil {
		fmt.Fprintf(stderr, "foreman verify: %v\n", err)
		return 2
	}
	pkgs, err := goList(ctx, repo.Root)
	if err != nil {
		fmt.Fprintf(stderr, "foreman verify: %v\n", err)
		return 2
	}
	plan := MakePlan(repo.Root, cfg, changed, pkgs)
	if o.Plan {
		printPlan(stdout, cfg, plan)
		return 0
	}
	r := &runner{ctx: ctx, repo: repo, cfg: cfg, plan: plan, mb: mb, clk: o.Clk}
	return r.run(o, stdout, stderr)
}

type runner struct {
	ctx  context.Context
	repo ops.Repo
	cfg  ops.Config
	plan Plan
	mb   string
	clk  clock.Clock
}

func (r *runner) run(o Options, stdout, stderr io.Writer) int {
	start := r.clk.Now()
	tree, terr := r.repo.TreeHash(r.ctx)
	var results []result
	add := func(name string, f func() (string, error)) bool {
		t0 := r.clk.Now()
		out, err := f()
		res := result{name: name, ok: err == nil, out: out, took: r.clk.Now().Sub(t0)}
		if err != nil {
			res.out = strings.TrimRight(out, "\n") + "\n" + err.Error()
		}
		results = append(results, res)
		return res.ok
	}
	skip := func(name, why string) { results = append(results, result{name: name, ok: true, skip: why}) }

	if len(r.plan.GoFiles) > 0 {
		add("gofmt", func() (string, error) {
			out, err := r.exec(nil, append([]string{"gofmt", "-l"}, r.plan.GoFiles...))
			if err == nil && strings.TrimSpace(out) != "" {
				return "needs gofmt:\n" + out, fmt.Errorf("gofmt -l listed files")
			}
			return out, err
		})
	}
	buildOK := true
	if _, err := os.Stat(filepath.Join(r.repo.Root, "go.mod")); err == nil {
		buildOK = add("build", func() (string, error) { return r.exec(nil, []string{"go", "build", "./..."}) })
		switch {
		case !buildOK:
			skip("vet", "build failed")
			skip("test", "build failed")
		default:
			if len(r.plan.VetArgs) > 0 {
				add("vet", func() (string, error) { return r.exec(nil, append([]string{"go", "vet"}, r.plan.VetArgs...)) })
			}
			if len(r.plan.TestArgs) > 0 {
				env := []string{fmt.Sprintf("GOMAXPROCS=%d", r.cfg.Verify.GoMaxProcs)}
				add("test", func() (string, error) { return r.exec(env, append([]string{"go", "test"}, r.plan.TestArgs...)) })
			}
		}
	}
	add("privacy", r.privacy)
	for _, s := range r.cfg.Verify.Steps {
		add(s.Name, func() (string, error) { return r.exec(nil, s.Run) })
	}

	took := r.clk.Now().Sub(start)
	logPath, lerr := r.writeLog(results)
	var failed []string
	for _, x := range results {
		if !x.ok {
			failed = append(failed, x.name)
		}
	}
	st := ops.State{Pass: len(failed) == 0 && terr == nil, Tree: tree, Base: r.mb, At: r.clk.Now(), Failed: failed}
	if err := ops.WriteState(r.repo.StateDir(r.cfg), st); err != nil {
		fmt.Fprintf(stderr, "foreman verify: write state: %v\n", err)
	}
	if lerr != nil {
		fmt.Fprintf(stderr, "foreman verify: write log: %v\n", lerr)
	}
	if terr != nil {
		fmt.Fprintf(stderr, "foreman verify: cannot hash the working tree: %v\n", terr)
	}
	if o.Full {
		for _, x := range results {
			fmt.Fprint(stdout, formatLog(x))
		}
	}
	writeSummary(stdout, summary{results: results, plan: r.plan, took: took, tree: tree, log: logPath, pass: st.Pass})
	if st.Pass {
		return 0
	}
	return 1
}

// exec runs argv in the repository root with stdin from /dev/null.
func (r *runner) exec(env, argv []string) (string, error) {
	cmd := exec.CommandContext(r.ctx, argv[0], argv[1:]...)
	cmd.Dir = r.repo.Root
	cmd.Env = append(os.Environ(), env...)
	var buf bytes.Buffer
	cmd.Stdout, cmd.Stderr = &buf, &buf
	defer shorttmp.ShareGoCache(cmd)() // D-599
	err := cmd.Run()
	return buf.String(), err
}

// privacy scans the changed files and the branch's commits with privguard.
func (r *runner) privacy() (string, error) {
	pc := privguard.Config{Literals: r.cfg.Privacy.Literals}
	if data, err := os.ReadFile(filepath.Join(r.repo.Root, filepath.FromSlash(r.cfg.Privacy.Allow))); err == nil {
		if pc.AllowReasons, err = privguard.ParseAllowReasons(data); err != nil {
			return "", fmt.Errorf("%s: %w", r.cfg.Privacy.Allow, err)
		}
	}
	sc, err := privguard.New(pc)
	if err != nil {
		return "", err
	}
	var findings []privguard.Finding
	for _, f := range r.plan.Files {
		data, err := os.ReadFile(filepath.Join(r.repo.Root, filepath.FromSlash(f)))
		if err != nil {
			continue
		}
		findings = append(findings, sc.Scan(f, data)...)
	}
	cf, err := sc.CheckRange(r.ctx, r.repo.Root, r.mb+"..HEAD")
	if err != nil {
		return "", err
	}
	findings = append(findings, cf...)
	if len(findings) == 0 {
		return "", nil
	}
	var b strings.Builder
	for _, f := range findings {
		b.WriteString(f.String() + "\n")
	}
	return b.String(), fmt.Errorf("%d privacy finding(s)", len(findings))
}

func (r *runner) writeLog(results []result) (string, error) {
	dir := r.repo.StateDir(r.cfg)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	var b strings.Builder
	for _, x := range results {
		b.WriteString(formatLog(x))
	}
	p := filepath.Join(dir, "verify.log")
	return p, os.WriteFile(p, []byte(b.String()), 0o644)
}
