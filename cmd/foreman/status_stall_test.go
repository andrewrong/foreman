package main

import (
	"bytes"
	"context"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/cli/clitest"
	"github.com/andrewrong/foreman/internal/cli/keepercmd"
	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/keeper/services"
)

// test:status-reports-stalled-keeper (D-628): `foreman status`, with foremand
// down, says the keeper stopped finishing rounds and when the last one ended.
func TestStatusReportsStalledKeeper(t *testing.T) {
	home := keeperHome(t, appService)
	t.Setenv("FOREMAN_HOME", home)
	clitest.HoldKeeperLock(t, home)
	all, eff, err := keepercmd.Load(home)
	if err != nil {
		t.Fatal(err)
	}
	// The round ends on a clock in the past; status reads the real one.
	k, err := keepercmd.NewKeeper(home, clock.NewFake(time.Date(2020, 1, 2, 3, 4, 0, 0, time.Local)), io.Discard, all, eff)
	if err != nil {
		t.Fatal(err)
	}
	k.DockerWatch = func(context.Context, []*services.Service) {}
	if err := k.Poll(context.Background()); err != nil {
		t.Fatal(err)
	}
	var out, errb bytes.Buffer
	if code := run([]string{"status"}, &out, &errb); code != 0 {
		t.Fatalf("code %d: %s", code, errb.String())
	}
	for _, want := range []string{"keeper 检查停滞，最后一轮完成于 01-02 03:04", "最后已知："} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("status lacks %q:\n%s", want, out.String())
		}
	}
}
