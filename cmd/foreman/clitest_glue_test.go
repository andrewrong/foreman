package main

import (
	"testing"

	"github.com/andrewrong/foreman/internal/cli/clitest"
)

// Shared fixtures live in internal/cli/clitest; these keep the tests here short.
const (
	keeperRuntimeTOML = clitest.KeeperRuntimeTOML
	leakRolesTOML     = clitest.LeakRolesTOML
	appService        = clitest.AppService
)

func shortHome(t *testing.T) string { t.Helper(); return clitest.ShortHome(t) }

func writeConfig(t *testing.T, home string, files map[string]string) {
	t.Helper()
	clitest.WriteConfig(t, home, files)
}

func keeperHome(t *testing.T, servicesTOML string) string {
	t.Helper()
	return clitest.KeeperHome(t, servicesTOML)
}

func holdKeeperLock(t *testing.T, home string) { t.Helper(); clitest.HoldKeeperLock(t, home) }
