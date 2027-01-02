package shipcmd

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"github.com/andrewrong/foreman/internal/cli/clicore"
	"github.com/andrewrong/foreman/internal/cli/keepercmd"
	"io"
	"maps"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/config/schema"
	"github.com/andrewrong/foreman/internal/forge/client"
	"github.com/andrewrong/foreman/internal/forge/shipci"
	"github.com/andrewrong/foreman/internal/harness/claude"
	"github.com/andrewrong/foreman/internal/keeper/deploy"
	"github.com/andrewrong/foreman/internal/keeper/services"
	"github.com/andrewrong/foreman/internal/keeper/supervise"
	"github.com/andrewrong/foreman/internal/ops/cpubudget"
	"github.com/andrewrong/foreman/internal/ops/ship"
	"github.com/andrewrong/foreman/internal/ops/ship/gate"
	"github.com/andrewrong/foreman/internal/secrets"
)

const (
	shipService = "foreman"
	// srtProbePkg marks a repository that carries the real-sandbox tests.
	srtProbePkg = "internal/sandbox/probe"
)

func srtTests() []string {
	return []string{"TestSandboxReadAllowlist", "TestSessionGoCacheClonedInSrt", "TestSandboxProbeGitCommit",
		"TestSandboxProbeNoCredentials", "TestSandboxProbePortDeny", "TestSessionToolchainFromMise", "TestL0GitReadsHistoryUnderRealSandbox",
		"TestLayer5OtherTempDeniedWithoutTokens", "TestProdSessionDaemonSocketDeniedInSrt",
		"TestSandboxLoopbackLivePortsDenied", "TestSrtPatchRefusesUnknownFormat", "TestSandboxLogDirsDenied"}
}

func srtPkgs() []string {
	return []string{"./internal/sandbox/probe", "./internal/stage/check", "./internal/app/e2e/live"}
}

// Run is `foreman ship` (D-267): merge task branches into the dev branch,
// pass the gates and CI, push, deploy and verify.
func Run(args []string, stdout, stderr io.Writer) int {
	return RunClock(clock.Real(), args, stdout, stderr)
}

// RunClock is Run on the given clock (C-05: tests inject a fake one).
func RunClock(clk clock.Clock, args []string, stdout, stderr io.Writer) int {
	return RunGates(clk, func(c gate.Config) ship.Gates { return gate.New(c) }, args, stdout, stderr)
}

// RunGates is RunClock with the gates built by mk; tests pass a stub so
// the command wiring is checked without running the real tools (D-604).
func RunGates(clk clock.Clock, mk func(gate.Config) ship.Gates, args []string, stdout, stderr io.Writer) int {
	return runHome(os.Getenv("FOREMAN_HOME"), clk, mk, args, stdout, stderr)
}

// runHome is RunGates for the foreman home it is given.
func runHome(home string, clk clock.Clock, mk func(gate.Config) ship.Gates, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("ship", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dryRun := fs.Bool("dry-run", false, "merge and gate, then restore dev; push nothing")
	check := fs.Bool("check", false, "pre-flight: merge, run every gate, report PASS or FAIL per gate; push, wait for CI and deploy nothing (D-519)")
	var with []string
	fs.Func("with", "with --check: also merge this pending branch (repeatable)", func(v string) error {
		with = append(with, v)
		return nil
	})
	noDeploy := fs.Bool("no-deploy", false, "stop after pushing the dev branch")
	onlyDeploy := fs.Bool("only-deploy", false, "deploy and verify the remote dev branch (resume after an interrupted ship)")
	dir := fs.String("dir", ".", "repository to ship from")
	var skip []string
	fs.Func("skip", "skip a warn-only gate: size, deadcode or advisor (repeatable)", func(v string) error {
		skip = append(skip, v)
		return nil
	})
	var noRed []string
	fs.Func("no-red-check", "skip the red check of one branch, e.g. a copy-only change (repeatable)", func(v string) error {
		noRed = append(noRed, v)
		return nil
	})
	var noDead, noAdv []string
	fs.Func("no-deadcode", "do not block on new unreachable funcs that live only in this branch (repeatable)", func(v string) error {
		noDead = append(noDead, v)
		return nil
	})
	fs.Func("no-advisor", "do not send this branch to the advisor review (repeatable)", func(v string) error {
		noAdv = append(noAdv, v)
		return nil
	})
	if err := fs.Parse(args); err != nil {
		return ship.ExitPrecondition
	}
	if home == "" {
		fmt.Fprintln(stderr, "foreman ship: FOREMAN_HOME is not set")
		return ship.ExitPrecondition
	}
	s, err := buildShip(clk, mk, home, *dir, stdout)
	if err != nil {
		fmt.Fprintf(stderr, "foreman ship: %v\n", err)
		return ship.ExitPrecondition
	}
	s.Branches, s.Skip = fs.Args(), skip
	s.Check = *check
	if *check {
		if len(with) > 0 || len(s.Branches) == 0 {
			if s.Branches, err = checkBranches(s.Git, s.Branches, with); err != nil {
				fmt.Fprintf(stderr, "foreman ship: %v\n", err)
				return ship.ExitPrecondition
			}
		}
	} else if len(with) > 0 {
		fmt.Fprintln(stderr, "foreman ship: --with needs --check")
		return ship.ExitPrecondition
	}
	s.NoRedCheck, s.NoDeadcode, s.NoAdvisor = noRed, noDead, noAdv
	s.AllowRevert = os.Getenv("SHIP_ALLOW_REVERT") == "1"
	s.DryRun, s.NoDeploy, s.OnlyDeploy = *dryRun, *noDeploy, *onlyDeploy
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	return s.Run(ctx)
}

// checkBranches is the branch list of a --check run: the given branches, or the
// checked-out one when there are none (its name, or its commit when HEAD is
// detached), then the --with branches, each once (D-519).
func checkBranches(git ship.Git, given, with []string) ([]string, error) {
	out := slices.Clone(given)
	if len(out) == 0 {
		cur, err := git.Run(context.Background(), "branch", "--show-current")
		if err != nil {
			return nil, fmt.Errorf("find the current branch: %w", err)
		}
		if cur = strings.TrimSpace(cur); cur == "" {
			if cur, err = git.Run(context.Background(), "rev-parse", "HEAD"); err != nil {
				return nil, fmt.Errorf("resolve HEAD: %w", err)
			}
			cur = strings.TrimSpace(cur)
		}
		out = []string{cur}
	}
	for _, b := range with {
		if !slices.Contains(out, b) {
			out = append(out, b)
		}
	}
	return out, nil
}

// buildShip wires one run from the effective configuration: [ship] of
// runtime.toml, the GitHub token from the secrets directory, the keeper for
// deploy and health, and the repository's own tools for the gates.
func buildShip(clk clock.Clock, mk func(gate.Config) ship.Gates, home, dir string, out io.Writer) (*ship.Ship, error) {
	repo, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	all, eff, err := keepercmd.Load(home)
	if err != nil {
		return nil, err
	}
	svc := all[shipService]
	proj, ok := eff.Projects[shipService]
	if svc == nil || !ok {
		return nil, fmt.Errorf("project %q is not configured", shipService)
	}
	owner, name, ok := strings.Cut(proj.GitHubRepo, "/")
	if !ok {
		return nil, fmt.Errorf("project %q: github_repo %q is not owner/name", shipService, proj.GitHubRepo)
	}
	tok, err := secrets.Read(eff.Runtime.SecretsDir, clicore.GithubTokenSecret, secrets.Token)
	if err != nil {
		return nil, err
	}
	cfg := eff.Runtime.Ship
	out = ship.SyncWriter(out) // CI wait and slow gates print concurrently
	fc := client.New(client.Config{BaseURL: cfg.GithubAPI, Token: tok.Reveal(), Clock: clk})
	git := ship.Git{Dir: repo}
	common, err := git.Run(context.Background(), "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		return nil, fmt.Errorf("find the git common dir: %w", err)
	}
	svcs := cosourced(all, eff, svc)
	privacy, err := ownGate(clk, home, repo, eff, proj, tok.Reveal(), out)
	if err != nil {
		return nil, err
	}
	return &ship.Ship{
		Config: ship.Config{
			Remote: cfg.Remote, Dev: cfg.DevBranch, CIBranch: cfg.CIBranch,
			CIPoll: cfg.CIPoll.D(), CITimeout: cfg.CITimeout.D(), VerifyTimeout: cfg.VerifyTimeout.D(),
			CleanupCmd:    cleanupCommand(cfg.CleanupCommand),
			GateTokenFile: filepath.Join(eff.Runtime.SecretsDir, "foreman."+clicore.GithubTokenSecret),
			LockPath:      filepath.Join(strings.TrimSpace(common), "foreman-ship.lock"), Session: shipSession(), RecordDir: filepath.Join(repo, ".local", "logs", "ship"),
		},
		Git: git, Clock: clk, Out: out, Privacy: privacy,
		CI:     shipci.CI{Client: fc, Owner: owner, Repo: name, Workflow: cfg.Workflow},
		Gates:  mk(withCPU(gateConfig(repo, localRoot(repo, common), eff.Runtime, out), clk)),
		Spec:   gate.New(withCPU(gate.Config{Dir: repo, Out: out}, clk)),
		Deploy: keeperDeployer{home: home, svcs: svcs}, Pressure: ship.HostPressure, // D-587
		ProcGuard: func() error {
			for _, s := range svcs {
				if err := ship.CheckProcessGroup(syscall.Getpgrp(), servicePgid(s)); err != nil {
					return err
				}
			}
			return nil
		},
	}, nil
}

// withCPU routes the gate's go commands through the shared CPU budget (D-604).
func withCPU(c gate.Config, clk clock.Clock) gate.Config {
	c.CPU = cpubudget.ForGates(clk)
	return c
}

// cleanupCommand splits ship.cleanup_command; empty or "unset" is off.
func cleanupCommand(v string) []string {
	if v == "unset" {
		return nil
	}
	return strings.Fields(v)
}

// localRoot is the checkout whose .local directory holds the gate tools: the
// repository itself, or, in a linked worktree (which has no .local), the main
// checkout (D-519).
func localRoot(repo, common string) string {
	if fileExists(filepath.Join(repo, ".local")) {
		return repo
	}
	if main := filepath.Dir(strings.TrimSpace(common)); fileExists(filepath.Join(main, ".local")) {
		return main
	}
	return repo
}

// gateConfig points the gates at the local tools under local/.local. A tool that
// is not there switches its gate off with a warning, as ship.sh did.
func gateConfig(repo, local string, rt schema.Runtime, out io.Writer) gate.Config {
	c := gate.Config{Dir: repo, Out: out, Advisor: claude.Consult{Env: rt.Models.Env()}, AdvisorModel: rt.Ship.AdvisorModel, TmpRoot: rt.TmpRoot}
	if p := filepath.Join(local, ".local", "bin", "redcheck.sh"); fileExists(p) {
		c.Redcheck = p
	}
	if p := filepath.Join(local, ".local", "tools", "bin", "deadcode"); fileExists(p) {
		c.DeadcodeBin = p
	}
	if rt.Sandbox.SrtPath != "" && fileExists(filepath.Join(repo, filepath.FromSlash(srtProbePkg))) {
		c.SRT = gate.SRT{Tests: srtTests(), Pkgs: srtPkgs(),
			Env: []string{"FOREMAN_TEST_SRT=" + rt.Sandbox.SrtPath, "FOREMAN_TEST_NODE_DIR=" + rt.Sandbox.NodeDir}}
	}
	return c
}

func fileExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

// cosourced is every service keeper builds from the same repository and ref
// as svc (D-498): the built-ins and the services.toml overrides alike, svc
// first and the rest by name. A service without a ref follows the default
// branch of the project that serves its repository; an external service is
// deployed elsewhere and is left out.
func cosourced(all map[string]*services.Service, eff *schema.Effective, svc *services.Service) []*services.Service {
	ref := func(s *services.Service) string {
		if s.Ref != "" {
			return s.Ref
		}
		for _, p := range eff.Projects {
			if p.GitHubRepo == s.Repo {
				return p.DefaultBranch
			}
		}
		return ""
	}
	out := []*services.Service{svc}
	for _, name := range slices.Sorted(maps.Keys(all)) {
		if s := all[name]; s != svc && !s.External() && s.Repo == svc.Repo && ref(s) == ref(svc) {
			out = append(out, s)
		}
	}
	return out
}

// keeperDeployer deploys through the keeper's inbox and reads the live version
// and health the way keeper does (ops may not import the keeper).
type keeperDeployer struct {
	home string
	svcs []*services.Service
}

// Deploy queues one request for all services so the keeper shares the build.
func (d keeperDeployer) Deploy(context.Context) error {
	names := make([]string, len(d.svcs))
	for i, s := range d.svcs {
		names[i] = s.Name
	}
	return keepercmd.RequestDeploys(d.home, names)
}

func (d keeperDeployer) Current(ctx context.Context) ([]ship.Current, error) {
	var out []ship.Current
	for _, s := range d.svcs {
		healthy := s.Health != "" && supervise.Healthy(ctx, s.Health)
		c := ship.Current{Service: s.Name, SHA: deploy.CurrentSHA(s), Healthy: healthy}
		if !healthy {
			c.Detail = "health check at " + s.Health + " failing"
		}
		out = append(out, c)
	}
	return out, nil
}

// servicePgid is the process group of the running service, 0 when it is not
// running or cannot be told.
func servicePgid(svc *services.Service) int {
	raw, err := os.ReadFile(filepath.Join(svc.Dir, "run", supervise.PidFileName))
	if err != nil {
		return 0
	}
	var p struct {
		Pid int `json:"pid"`
	}
	if json.Unmarshal(raw, &p) != nil || p.Pid <= 0 {
		return 0
	}
	pg, err := syscall.Getpgid(p.Pid)
	if err != nil && !errors.Is(err, syscall.ESRCH) {
		return 0
	}
	return pg
}

// shipSession names this run in the lock holder file: the agent session when the
// environment carries one, otherwise the user and pid.
func shipSession() string {
	for _, k := range []string{"FOREMAN_SESSION", "CLAUDE_SESSION_ID"} {
		if v := os.Getenv(k); v != "" {
			return v
		}
	}
	return fmt.Sprintf("%s/%d", os.Getenv("USER"), os.Getpid())
}
