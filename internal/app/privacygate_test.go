package app

import (
	"context"
	"testing"

	"github.com/andrewrong/foreman/internal/testkit"
	"github.com/andrewrong/foreman/internal/workspace/leaks"
	"github.com/andrewrong/privguard"
)

type reportsClean struct{}

func (reportsClean) Scan(context.Context, string, string, string, string) ([]privguard.Finding, error) {
	return nil, nil
}

// test:gate-proof-uses-pinned-scanner (D-704): a configuration that names no
// scanner, which is every one a daemon loads, gates with the pinned gitleaks;
// only test code puts another one in.
func TestGateProofUsesPinnedScanner(t *testing.T) {
	t.Parallel()
	dir := testkit.ShortDir(t, "gp")
	testkit.Git(t, dir, "init", "-q", "-b", "main")
	testkit.Git(t, dir, "commit", "-q", "--allow-empty", "-m", "seed")
	_, secret := testkit.FakeSecret()
	testkit.WriteFiles(t, dir, map[string]string{"cfg.txt": secret})
	testkit.Git(t, dir, "add", "-A")
	testkit.Git(t, dir, "commit", "-q", "-m", "add config")

	pinned, ok := (&App{}).gateProof(Config{}).Leaks.(leaks.Scanner)
	if !ok || len(pinned.Argv) != 0 {
		t.Fatalf("default scanner %#v, want the pinned gitleaks", (&App{}).gateProof(Config{}).Leaks)
	}
	found, err := pinned.Scan(context.Background(), dir, "HEAD~1", "HEAD", "")
	if err != nil || len(found) != 1 {
		t.Errorf("the default scanner found %v, err %v, want the one credential", found, err)
	}
	if got := (&App{}).gateProof(Config{Leaks: reportsClean{}}).Leaks; got != (reportsClean{}) {
		t.Errorf("an injected scanner is not used: %#v", got)
	}
}
