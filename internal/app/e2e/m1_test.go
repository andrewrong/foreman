package e2e

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/app"
	. "github.com/andrewrong/foreman/internal/app/e2e/kit"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/resource/gate"
	wsgit "github.com/andrewrong/foreman/internal/workspace/git"
)

func TestComposeRefusesNilLedgerAndLongHome(t *testing.T) {
	t.Parallel()
	if _, err := app.NewGate(gate.Options{}); err == nil {
		t.Fatal("gate built without a ledger")
	}
	f := NewFixture(t)
	clk := clock.NewFake(time.Unix(1_800_000_000, 0))
	_, ghURL := NewFakeGitHub(t, func(string) string { return "" })
	cfg := f.Config(clk, ghURL, nil)
	cfg.Ledger = nil
	if _, err := app.Compose(context.Background(), cfg); err == nil {
		t.Fatal("Compose accepted a nil Ledger")
	}
	cfg = f.Config(clk, ghURL, nil)
	cfg.Home = "/tmp/" + strings.Repeat("x", 60)
	if _, err := app.Compose(context.Background(), cfg); err == nil {
		t.Fatal("Compose accepted a FOREMAN_HOME too long for the srt socket path")
	}
	// D-074: session_git is an owner key; there is no built-in identity.
	cfg = f.Config(clk, ghURL, nil)
	cfg.SessionGit = wsgit.Identity{}
	if _, err := app.Compose(context.Background(), cfg); err == nil || !strings.Contains(err.Error(), "session_git") {
		t.Fatalf("Compose without session_git: %v", err)
	}
}
