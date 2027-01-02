package shipcmd

import (
	"context"
	"io"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/config/schema"
	"github.com/andrewrong/foreman/internal/ops/ship/gate"

	"github.com/andrewrong/foreman/internal/keeper/services"
	"github.com/andrewrong/foreman/internal/ops/ship"
)

// Test access to the unexported pieces the external tests exercise.
func Cosourced(all map[string]*services.Service, eff *schema.Effective, svc *services.Service) []*services.Service {
	return cosourced(all, eff, svc)
}

func GateConfig(repo, local string, rt schema.Runtime, out io.Writer) gate.Config {
	return gateConfig(repo, local, rt, out)
}

// NewDeployer is the keeper-backed deployer over svcs.
func NewDeployer(home string, svcs []*services.Service) interface {
	Current(context.Context) ([]ship.Current, error)
} {
	return keeperDeployer{home: home, svcs: svcs}
}

// RunHome is RunGates for a foreman home given as a value: tests that name
// their home this way can run in parallel.
func RunHome(home string, clk clock.Clock, mk func(gate.Config) ship.Gates, args []string, stdout, stderr io.Writer) int {
	return runHome(home, clk, mk, args, stdout, stderr)
}

// RealGates are the gates Run uses.
func RealGates(c gate.Config) ship.Gates { return gate.New(c) }

// BuildShip is the run `foreman ship` wires from home and repo.
func BuildShip(clk clock.Clock, mk func(gate.Config) ship.Gates, home, repo string, out io.Writer) (*ship.Ship, error) {
	return buildShip(clk, mk, home, repo, out)
}
