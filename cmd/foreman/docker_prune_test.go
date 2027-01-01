package main

import (
	"github.com/andrewrong/foreman/internal/cli/keepercmd"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/testkit"
)

// fakePruneDockerScript lists three images of the service web (the current
// one, a middle one and an old one), an untagged one that, as on Docker 29, only
// the dangling filter lists, and no containers; it logs every call.
const fakePruneDockerScript = `#!/bin/sh
echo "$*" >> "$FAKE_DOCKER_LOG"
case "$1" in
image) case "$2" in
	ls) case "$*" in
		*dangling=true*) echo sha256:dangle ;;
		*) printf 'sha256:cur\nsha256:mid\nsha256:old\n' ;;
		esac ;;
	inspect) printf 'sha256:cur|2026-01-03T00:00:00Z|1048576|["web:%s"]|arm64|["l1","l2"]\nsha256:mid|2026-01-02T00:00:00Z|2097152|["web:bbbbbbb"]|arm64|["l1","l3"]\nsha256:old|2026-01-01T00:00:00Z|3145728|["web:ccccccc"]|arm64|["l1","l4"]\n' "$FAKE_CUR"
		case "$*" in *sha256:dangle*) echo 'sha256:dangle|2026-01-01T00:00:00Z|4194304|[]|arm64|["l1","l5"]' ;; esac ;;
	esac ;;
esac
exit 0
`

// test:keeper-wires-docker-prune (D-602): the keeper as `foreman keeper` builds
// it, on a runtime.toml without [docker_prune], runs its first image cleanup as
// a dry run (no image rm, a Chinese owner notice listing the old image); with
// [docker_prune] apply = true the next weekly run removes only that old image.
func TestKeeperWiresDockerPrune(t *testing.T) {
	dk := newDockerKeeper(t, dockerService)
	dk.deployed(t)
	bin := filepath.Join(shortHome(t), "bin")
	testkit.Mkdir(t, bin)
	testkit.WriteFileMode(t, filepath.Join(bin, "docker"), fakePruneDockerScript, 0o755)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("FAKE_CUR", dk.sha[:7])
	_ = os.Remove(dk.logFile)

	dk.clk.Advance(2 * time.Hour) // past the retry delay of the run that failed during deploy
	dk.poll(t)
	raw, _ := os.ReadFile(dk.logFile)
	if strings.Contains(string(raw), "image rm") {
		t.Fatalf("the first run removed an image:\n%s", raw)
	}
	if n := dk.notices.String(); !strings.Contains(n, "试运行") || !strings.Contains(n, "web:ccccccc") || strings.Contains(n, "web:bbbbbbb") {
		t.Fatalf("owner notice of the dry run:\n%s\nlog:\n%s", n, raw)
	}

	// The owner enables it; the keeper restarts and its next weekly run deletes.
	rt := filepath.Join(dk.home, "config", "runtime.toml")
	b, _ := os.ReadFile(rt)
	testkit.WriteFileMode(t, rt, string(b)+"[docker_prune]\napply = true\n", 0o600)
	all, eff, err := keepercmd.Load(dk.home)
	if err != nil {
		t.Fatal(err)
	}
	k2, err := keepercmd.NewKeeper(dk.home, dk.clk, dk.notices, all, eff)
	if err != nil {
		t.Fatal(err)
	}
	dk.k = k2
	dk.clk.Advance(7 * 24 * time.Hour)
	dk.poll(t)
	raw, _ = os.ReadFile(dk.logFile)
	if got := strings.Count(string(raw), "image rm"); got != 2 || !strings.Contains(string(raw), "image rm web:ccccccc\n") ||
		!strings.Contains(string(raw), "image rm sha256:dangle\n") {
		t.Fatalf("weekly apply run should remove exactly web:ccccccc and the untagged image:\n%s", raw)
	}
}
