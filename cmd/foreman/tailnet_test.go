package main

import (
	"context"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/api/server"
)

// fakeTailnetScript: registry in $FAKE_TAILNET_STATE ("STATE name" lines), calls
// logged to $FAKE_TAILNET_LOG, register fails when $FAKE_TAILNET_FAIL is set.
const fakeTailnetScript = `#!/bin/sh
echo "$*" >> "$FAKE_TAILNET_LOG"
touch "$FAKE_TAILNET_STATE"
case "$1" in
status) echo "STATE NAME PORT BACKEND DETAIL"; while read s n; do echo "$s $n 28080 up x"; done < "$FAKE_TAILNET_STATE" ;;
register) [ -z "$FAKE_TAILNET_FAIL" ] || { echo "port 28080 is used by both a and b"; exit 2; }; echo "MISSING $2" >> "$FAKE_TAILNET_STATE" ;;
up) sed "s/^MISSING $2\$/ON $2/" "$FAKE_TAILNET_STATE" > "$FAKE_TAILNET_STATE.new" && mv "$FAKE_TAILNET_STATE.new" "$FAKE_TAILNET_STATE" ;;
esac
`

// tailnetRig: a keeper whose services.toml is tomlFmt with a fake tailnet-serve in place of %s.
func tailnetRig(t *testing.T, registry, tomlFmt string) (dk *dockerKeeper, logFile, state string) {
	t.Helper()
	work := shortHome(t)
	tool, logFile, state := filepath.Join(work, "tailnet-serve"), filepath.Join(work, "tailnet.log"), filepath.Join(work, "tailnet.state")
	if err := errors.Join(os.WriteFile(tool, []byte(fakeTailnetScript), 0o755), os.WriteFile(state, []byte(registry), 0o644)); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FAKE_TAILNET_LOG", logFile)
	t.Setenv("FAKE_TAILNET_STATE", state)
	return newDockerKeeper(t, strings.ReplaceAll(tomlFmt, "%s", tool)), logFile, state
}

// noteBox serves foremand's note mailbox on the keeper socket; it returns the notes.
func noteBox(t *testing.T, home string) *[]string {
	t.Helper()
	notes := new([]string)
	_ = os.MkdirAll(filepath.Join(home, "db"), 0o700)
	ln, err := server.Listen(home)
	if err != nil {
		t.Fatal(err)
	}
	add := func(_ context.Context, from, text string) (string, error) {
		*notes = append(*notes, from+": "+text)
		return "ok", nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	go func() { _ = server.Serve(ctx, ln, server.Source{Notes: &server.NoteHooks{Add: add}}.Handler()) }()
	t.Cleanup(cancel)
	return notes
}

// watch runs the keeper's periodic pass over every service, without deploying.
func (dk *dockerKeeper) watch(t *testing.T) {
	t.Helper()
	all, _, err := loadKeeper(dk.home)
	if err != nil {
		t.Fatal(err)
	}
	dk.k.DockerWatch(context.Background(), slices.Collect(maps.Values(all)))
}

func fileText(p string) string { b, _ := os.ReadFile(p); return string(b) }

const tailnetWebTOML = dockerService + "\n[services.web.tailnet]\non = true\nport = 28080\ntool = \"%s\"\n"

// test:keeper-tailnet-registers-on-deploy (D-511): a deploy registers the service
// (https by default) and brings it up; a lost mapping comes back without a second register.
func TestKeeperTailnetRegistersOnDeploy(t *testing.T) {
	dk, logFile, state := tailnetRig(t, "", tailnetWebTOML)
	dk.deployed(t)
	dk.poll(t)
	log := fileText(logFile)
	if !strings.Contains(log, "register web --port 28080 --proto https\nup web\n") || fileText(state) != "ON web\n" {
		t.Fatalf("tool calls:\n%s\nregistry %q", log, fileText(state))
	}
	if err := os.WriteFile(state, []byte("MISSING web\n"), 0o600); err != nil { // the mapping is lost
		t.Fatal(err)
	}
	dk.clk.Advance(10 * time.Minute)
	dk.poll(t)
	if fileText(state) != "ON web\n" || strings.Count(fileText(logFile), "register") != 1 {
		t.Fatalf("after drift: registry %q, calls:\n%s", fileText(state), fileText(logFile))
	}
}

// test:keeper-tailnet-failure-note (D-511): a failed register or a missing tool leaves one note per service, never an owner notice.
func TestKeeperTailnetFailureNote(t *testing.T) {
	for _, c := range []struct {
		name, toml, fail, want string
		count                  int
	}{
		{"register fails", tailnetWebTOML, "1", "port 28080 is used by both a and b", 1},
		{"tool missing", "[tailnet]\ntool = \"/nonexistent/tailnet-serve\"\n" + dockerService + "\n[services.web.tailnet]\non = true\nport = 28080\n", "", "/nonexistent/tailnet-serve", 2}, // web and the built-in foreman-web
	} {
		t.Run(c.name, func(t *testing.T) {
			dk, _, _ := tailnetRig(t, "", c.toml)
			t.Setenv("FAKE_TAILNET_FAIL", c.fail)
			notes := noteBox(t, dk.home)
			dk.watch(t)
			dk.watch(t) // inside the note interval: quiet
			if len(*notes) != c.count || !strings.HasPrefix((*notes)[0], "keeper: ") || !strings.Contains((*notes)[0], c.want) {
				t.Fatalf("notes %q", *notes)
			}
			if strings.Contains(dk.notices.String(), "tailnet") {
				t.Errorf("owner notices mention tailnet: %q", dk.notices.String())
			}
		})
	}
}

// test:keeper-tailnet-builtin-web (D-511): foreman-web is registered over https on
// web.listen's port; an entry already on or owner-disabled is untouched; a tailnet-only entry turns it off.
func TestKeeperTailnetBuiltinWeb(t *testing.T) {
	const top = "[tailnet]\ntool = \"%s\"\n"
	for _, c := range []struct{ name, registry, toml, calls string }{
		{"absent", "", top, "status\nregister foreman-web --port 27741 --proto https\nup foreman-web\n"},
		{"already on", "ON foreman-web\n", top, "status\n"},
		{"disabled by owner", "OFF foreman-web\n", top, "status\n"},
		{"turned off", "", top + "[services.foreman-web.tailnet]\non = false\n", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			dk, logFile, _ := tailnetRig(t, c.registry, c.toml)
			dk.watch(t)
			if got := fileText(logFile); got != c.calls {
				t.Fatalf("tool calls %q, want %q", got, c.calls)
			}
		})
	}
}
