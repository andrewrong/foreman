package keepercmd_test

import (
	"context"
	"io"
	"path/filepath"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/cli/clitest"
	"github.com/andrewrong/foreman/internal/cli/keepercmd"
	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/testkit"
)

// TestConfigCheckHeldProjectDoesNotBlockDeploy: exit 3 of `config check` means
// the config loads and one project is held; the keeper still deploys the
// release, and any other failure still refuses it (D-692).
func TestConfigCheckHeldProjectDoesNotBlockDeploy(t *testing.T) {
	home := clitest.KeeperHome(t, clitest.AppService)
	all, eff, err := keepercmd.Load(home)
	if err != nil {
		t.Fatal(err)
	}
	k, err := keepercmd.NewKeeper(home, clock.NewFake(time.Date(2026, 12, 30, 9, 0, 0, 0, time.UTC)), io.Discard, all, eff)
	if err != nil {
		t.Fatal(err)
	}
	check := func(exit string) error {
		bin := filepath.Join(t.TempDir(), "foreman")
		testkit.WriteFileMode(t, bin, "#!/bin/sh\nexit "+exit+"\n", 0o755)
		return k.ConfigCheck(context.Background(), bin)
	}
	if err := check("3"); err != nil {
		t.Errorf("a held project refused the release: %v", err)
	}
	if err := check("1"); err == nil {
		t.Error("a release that rejects the config was accepted")
	}
}
