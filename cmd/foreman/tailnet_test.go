package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/api/server"
)

// fakeTailnetScript is a tailnet-serve that keeps its registry in $FAKE_TAILNET_STATE
// (lines "STATE name") and logs every call to $FAKE_TAILNET_LOG; register fails
// when $FAKE_TAILNET_FAIL is set.
const fakeTailnetScript = `#!/bin/sh
echo "$*" >> "$FAKE_TAILNET_LOG"
touch "$FAKE_TAILNET_STATE"
case "$1" in
status) echo "STATE NAME PORT BACKEND DETAIL"; while read s n; do echo "$s $n 28080 up x"; done < "$FAKE_TAILNET_STATE" ;;
register) [ -n "$FAKE_TAILNET_FAIL" ] && { echo "port 28080 is used by both a and b"; exit 2; }
	echo "MISSING $2" >> "$FAKE_TAILNET_STATE" ;;
up) sed "s/^MISSING $2\$/ON $2/" "$FAKE_TAILNET_STATE" > "$FAKE_TAILNET_STATE.new" && mv "$FAKE_TAILNET_STATE.new" "$FAKE_TAILNET_STATE" ;;
esac
exit 0
`

func tailnetKeeper(t *testing.T) (dk *dockerKeeper, logFile, state string) {
	t.Helper()
	work := shortHome(t)
	tool := filepath.Join(work, "tailnet-serve")
	if err := os.WriteFile(tool, []byte(fakeTailnetScript), 0o755); err != nil {
		t.Fatal(err)
	}
	logFile, state = filepath.Join(work, "tailnet.log"), filepath.Join(work, "tailnet.state")
	t.Setenv("FAKE_TAILNET_LOG", logFile)
	t.Setenv("FAKE_TAILNET_STATE", state)
	dk = newDockerKeeper(t, dockerService+"\n[services.web.tailnet]\non = true\nport = 28080\ntool = \""+tool+"\"\n")
	return dk, logFile, state
}

// test:keeper-tailnet-registers-on-deploy (D-511): in the keeper as `foreman
// keeper` builds it, deploying a service whose services.toml turns tailnet on
// registers it with the configured port (https by default) and brings it up
// through the configured tool; once the mapping is gone the next pass brings it
// up again, and nothing is said to the owner.
func TestKeeperTailnetRegistersOnDeploy(t *testing.T) {
	dk, logFile, state := tailnetKeeper(t)
	dk.deployed(t)
	dk.poll(t)
	raw, _ := os.ReadFile(logFile)
	log := string(raw)
	if !strings.Contains(log, "register web --port 28080 --proto https\n") || !strings.Contains(log, "up web\n") ||
		strings.Index(log, "register web") > strings.Index(log, "up web") {
		t.Fatalf("tool calls:\n%s", log)
	}
	if got, _ := os.ReadFile(state); string(got) != "ON web\n" {
		t.Fatalf("registry after deploy: %q", got)
	}
	// drift: tailscale serve lost the mapping; the periodic pass puts it back
	if err := os.WriteFile(state, []byte("MISSING web\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	dk.clk.Advance(10 * time.Minute)
	dk.poll(t)
	if got, _ := os.ReadFile(state); string(got) != "ON web\n" {
		t.Fatalf("registry after drift: %q", got)
	}
	if strings.Count(string(mustRead(t, logFile)), "register") != 1 {
		t.Errorf("an entry that exists was registered again:\n%s", mustRead(t, logFile))
	}
	if strings.Contains(dk.notices.String(), "tailnet") {
		t.Errorf("owner notices mention tailnet: %q", dk.notices.String())
	}
}

// test:keeper-tailnet-failure-note (D-511): a register that fails reaches the
// main window's note mailbox through foremand's socket and is not an owner
// notice.
func TestKeeperTailnetFailureNote(t *testing.T) {
	dk, _, _ := tailnetKeeper(t)
	t.Setenv("FAKE_TAILNET_FAIL", "1")
	var notes []string
	if err := os.MkdirAll(filepath.Join(dk.home, "db"), 0o700); err != nil {
		t.Fatal(err)
	}
	ln, err := server.Listen(dk.home)
	if err != nil {
		t.Fatal(err)
	}
	src := server.Source{Notes: &server.NoteHooks{Add: func(_ context.Context, from, text string) (string, error) {
		notes = append(notes, from+": "+text)
		return "ok", nil
	}}}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); _ = server.Serve(ctx, ln, src.Handler()) }()
	t.Cleanup(func() { cancel(); <-done })
	dk.deployed(t)
	dk.poll(t)
	if len(notes) != 1 || !strings.HasPrefix(notes[0], "keeper: ") || !strings.Contains(notes[0], "web") || !strings.Contains(notes[0], "port 28080 is used by both a and b") {
		t.Fatalf("notes %q", notes)
	}
	if strings.Contains(dk.notices.String(), "tailnet") {
		t.Errorf("owner notices mention tailnet: %q", dk.notices.String())
	}
}

func mustRead(t *testing.T, p string) []byte {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return b
}
