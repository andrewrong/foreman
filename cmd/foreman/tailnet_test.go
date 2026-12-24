package main

import (
	"context"
	"errors"
	"github.com/andrewrong/foreman/internal/cli/clitest"
	"github.com/andrewrong/foreman/internal/cli/keepercmd"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/api/server"
)

// fakeTailnetScript: registry in $FAKE_TAILNET_STATE ("STATE name" lines), calls logged to $FAKE_TAILNET_LOG, register fails when $FAKE_TAILNET_FAIL is set.
const fakeTailnetScript = `#!/bin/sh
echo "$*" >> "$FAKE_TAILNET_LOG"
touch "$FAKE_TAILNET_STATE"
case "$1" in
status) echo "STATE NAME PORT BACKEND DETAIL"; while read s n; do echo "$s $n 28080 up x"; done < "$FAKE_TAILNET_STATE" ;;
register) [ -z "$FAKE_TAILNET_FAIL" ] || { echo "port 28080 is used by both a and b"; exit 2; }; echo "MISSING $2" >> "$FAKE_TAILNET_STATE" ;;
up) sed "s/^MISSING $2\$/ON $2/" "$FAKE_TAILNET_STATE" > "$FAKE_TAILNET_STATE.new" && mv "$FAKE_TAILNET_STATE.new" "$FAKE_TAILNET_STATE" ;;
esac
`

// tailnetRig: a keeper whose services.toml is tomlFmt with a fake tailnet-serve for %s; the fake is also first on PATH,
// so a service without its own tool (the built-in foreman-web) never reaches one the host has.
func tailnetRig(t *testing.T, tomlFmt string) (dk *dockerKeeper, logFile, state string) {
	work := shortHome(t)
	tool, logFile, state := filepath.Join(work, "tailnet-serve"), filepath.Join(work, "tailnet.log"), filepath.Join(work, "tailnet.state")
	if err := errors.Join(os.WriteFile(tool, []byte(fakeTailnetScript), 0o755), os.WriteFile(state, nil, 0o644)); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", work+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("FAKE_TAILNET_LOG", logFile)
	t.Setenv("FAKE_TAILNET_STATE", state)
	return newDockerKeeper(t, strings.ReplaceAll(tomlFmt, "%s", tool)), logFile, state
}

func noteBox(t *testing.T, home string) *[]string {
	notes := new([]string)
	add := func(_ context.Context, from, text, _ string) (string, error) {
		*notes = append(*notes, from+": "+text)
		return "ok", nil
	}
	clitest.ServeSource(t, home, server.Source{Notes: &server.NoteHooks{Add: add}})
	return notes
}

// watch runs keeper's periodic pass over every service, without deploying.
func (dk *dockerKeeper) watch(t *testing.T) {
	all, _, _ := keepercmd.Load(dk.home) // a load failure leaves nothing to watch, which the callers' asserts catch
	dk.k.DockerWatch(context.Background(), slices.Collect(maps.Values(all)))
}

func fileText(p string) string { b, _ := os.ReadFile(p); return string(b) }

const tailnetWebTOML = dockerService + "\n[services.web.tailnet]\non = true\nport = 28080\ntool = \"%s\"\n"

// test:keeper-tailnet-registers-on-deploy (D-511): a deploy registers the service
// (https by default) and brings it up (drift healing: internal/keeper/tailnet).
func TestKeeperTailnetRegistersOnDeploy(t *testing.T) {
	dk, logFile, state := tailnetRig(t, tailnetWebTOML)
	dk.deployed(t)
	dk.poll(t)
	log := fileText(logFile)
	if !strings.Contains(log, "register web --port 28080 --proto https\nup web\n") || !strings.Contains(fileText(state), "ON web\n") { // foreman-web is registered too, in map order
		t.Fatalf("tool calls:\n%s\nregistry %q", log, fileText(state))
	}
}

// test:keeper-tailnet-failure-note (D-511): a failed register or a missing tool leaves one note per service, never an owner notice.
func TestKeeperTailnetFailureNote(t *testing.T) {
	for _, c := range []struct{ name, toml, fail, want, count string }{
		{"register fails", tailnetWebTOML, "1", "port 28080 is used by both a and b", "2"},                                                                                                    // web and the built-in foreman-web, both through the fake
		{"tool missing", "[tailnet]\ntool = \"/nonexistent/tailnet-serve\"\n" + dockerService + "\n[services.web.tailnet]\non = true\nport = 28080\n", "", "/nonexistent/tailnet-serve", "2"}, // web and the built-in foreman-web
	} {
		t.Run(c.name, func(t *testing.T) {
			dk, _, _ := tailnetRig(t, c.toml)
			t.Setenv("FAKE_TAILNET_FAIL", c.fail)
			notes := noteBox(t, dk.home)
			dk.watch(t)
			if strconv.Itoa(len(*notes)) != c.count || !strings.HasPrefix((*notes)[0], "keeper: ") || !strings.Contains((*notes)[0], c.want) {
				t.Fatalf("notes %q", *notes)
			}
			if strings.Contains(dk.notices.String(), "tailnet") {
				t.Errorf("owner notices mention tailnet: %q", dk.notices.String())
			}
		})
	}
}

// test:keeper-tailnet-builtin-web (D-511): foreman-web is registered over https on
// web.listen's port; a tailnet-only entry turns it off (on/owner-disabled entries: internal/keeper/tailnet).
func TestKeeperTailnetBuiltinWeb(t *testing.T) {
	const top = "[tailnet]\ntool = \"%s\"\n"
	for _, c := range []struct{ name, toml, calls string }{
		{"absent", top, "status\nregister foreman-web --port 27741 --proto https\nup foreman-web\n"},
		{"turned off", top + "[services.foreman-web.tailnet]\non = false\n", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			dk, logFile, _ := tailnetRig(t, c.toml)
			dk.watch(t)
			if got := fileText(logFile); got != c.calls {
				t.Fatalf("tool calls %q, want %q", got, c.calls)
			}
		})
	}
}
