package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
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
	"github.com/andrewrong/foreman/internal/ops/ship"
	"github.com/andrewrong/foreman/internal/ops/ship/gate"
	"github.com/andrewrong/foreman/internal/secrets"
	wgit "github.com/andrewrong/foreman/internal/workspace/git"
)

const (
	githubTokenSecret = "github.token"
	shipService       = "foreman"
	// srtProbePkg marks a repository that carries the real-sandbox tests.
	srtProbePkg = "internal/sandbox/probe"
)

func srtTests() []string {
	return []string{"TestSandboxReadAllowlist", "TestSessionGoCacheClonedInSrt", "TestSandboxProbeGitCommit",
		"TestSandboxProbeNoCredentials", "TestSessionToolchainFromMise", "TestL0GitReadsHistoryUnderRealSandbox",
		"TestLayer5OtherTempDeniedWithoutTokens", "TestProdSessionSocketReachableInSrt", "TestProdSessionDaemonSocketDeniedInSrt",
		"TestProdSessionSocketUnreachableWithoutLocalBindInSrt"}
}

func srtPkgs() []string {
	return []string{"./internal/sandbox/probe", "./internal/stage/check", "./internal/app/e2e/live"}
}

// runShip is `foreman ship` (D-267): merge task branches into the dev branch,
// pass the gates and CI, push, deploy and verify.
func runShip(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("ship", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dryRun := fs.Bool("dry-run", false, "merge and gate, then restore dev; push nothing")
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
	home := os.Getenv("FOREMAN_HOME")
	if home == "" {
		fmt.Fprintln(stderr, "foreman ship: FOREMAN_HOME is not set")
		return ship.ExitPrecondition
	}
	s, err := buildShip(home, *dir, stdout)
	if err != nil {
		fmt.Fprintf(stderr, "foreman ship: %v\n", err)
		return ship.ExitPrecondition
	}
	s.Branches, s.Skip = fs.Args(), skip
	s.NoRedCheck, s.NoDeadcode, s.NoAdvisor = noRed, noDead, noAdv
	s.AllowRevert = os.Getenv("SHIP_ALLOW_REVERT") == "1"
	s.DryRun, s.NoDeploy, s.OnlyDeploy = *dryRun, *noDeploy, *onlyDeploy
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	return s.Run(ctx)
}

// buildShip wires one run from the effective configuration: [ship] of
// runtime.toml, the GitHub token from the secrets directory, the keeper for
// deploy and health, and the repository's own tools for the gates.
func buildShip(home, dir string, out io.Writer) (*ship.Ship, error) {
	repo, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	all, eff, err := loadKeeper(home)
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
	tok, err := secrets.Read(eff.Runtime.SecretsDir, githubTokenSecret, secrets.Token)
	if err != nil {
		return nil, err
	}
	cfg := eff.Runtime.Ship
	out = ship.SyncWriter(out) // CI wait and slow gates print concurrently
	clk := clock.Real()
	fc := client.New(client.Config{BaseURL: cfg.GithubAPI, Token: tok.Reveal(), Clock: clk})
	git := ship.Git{Dir: repo}
	common, err := git.Run(context.Background(), "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		return nil, fmt.Errorf("find the git common dir: %w", err)
	}
	// ship's git runs without the user's config, so its pushes authenticate
	// with the foreman token, as the daemon's do (D-462).
	pushEnv, err := git.RemoteEnv(context.Background(), cfg.Remote, func(url string) ([]string, error) {
		return wgit.AuthEnv(url, tok.Reveal())
	})
	if err != nil {
		return nil, err
	}
	return &ship.Ship{
		Config: ship.Config{
			PushEnv: pushEnv,
			Remote:  cfg.Remote, Dev: cfg.DevBranch, CIBranch: cfg.CIBranch,
			CIPoll: cfg.CIPoll.D(), CITimeout: cfg.CITimeout.D(), VerifyTimeout: cfg.VerifyTimeout.D(),
			CleanupCmd:    cleanupCommand(cfg.CleanupCommand),
			GateTokenFile: filepath.Join(eff.Runtime.SecretsDir, "foreman."+githubTokenSecret),
			LockPath:      filepath.Join(strings.TrimSpace(common), "foreman-ship.lock"), Session: shipSession(), RecordDir: filepath.Join(repo, ".local", "logs", "ship"),
		},
		Git: git, Clock: clk, Out: out,
		CI:     shipci.CI{Client: fc, Owner: owner, Repo: name, Workflow: cfg.Workflow},
		Gates:  gate.New(gateConfig(repo, eff.Runtime, out)),
		Spec:   gate.New(gate.Config{Dir: repo, Out: out}),
		Deploy: keeperDeployer{home: home, svc: svc},
		ProcGuard: func() error {
			return ship.CheckProcessGroup(syscall.Getpgrp(), servicePgid(svc))
		},
	}, nil
}

// cleanupCommand splits ship.cleanup_command; empty or "unset" is off.
func cleanupCommand(v string) []string {
	if v == "unset" {
		return nil
	}
	return strings.Fields(v)
}

// gateConfig points the gates at the repository's local tools. A tool that is
// not there switches its gate off with a warning, as ship.sh did.
func gateConfig(repo string, rt schema.Runtime, out io.Writer) gate.Config {
	c := gate.Config{Dir: repo, Out: out, Advisor: claude.Consult{}, AdvisorModel: rt.Ship.AdvisorModel}
	if p := filepath.Join(repo, ".local", "bin", "redcheck.sh"); fileExists(p) {
		c.Redcheck = p
	}
	if p := filepath.Join(repo, ".local", "tools", "bin", "deadcode"); fileExists(p) {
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

// keeperDeployer deploys through the keeper's inbox and reads the live version
// and health the way keeper does (ops may not import the keeper).
type keeperDeployer struct {
	home string
	svc  *services.Service
}

func (d keeperDeployer) Deploy(context.Context) error {
	return RequestDeploy(d.home, d.svc.Name, "", false)
}

func (d keeperDeployer) Current(ctx context.Context) (ship.Current, error) {
	healthy := d.svc.Health != "" && supervise.Healthy(ctx, d.svc.Health)
	c := ship.Current{SHA: deploy.CurrentSHA(d.svc), Healthy: healthy}
	if !healthy {
		c.Detail = "health check at " + d.svc.Health + " failing"
	}
	return c, nil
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
