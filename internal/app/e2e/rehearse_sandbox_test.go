package e2e

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/app"
	"github.com/andrewrong/foreman/internal/app/e2e/kit"
	"github.com/andrewrong/foreman/internal/config/schema"
	"github.com/andrewrong/foreman/internal/sandbox/launch"
	"github.com/andrewrong/foreman/internal/testkit"
)

// fakeSrt stands in for the srt binary the launcher execs: `srt --settings
// <file> -- argv...`. Like the real one it refuses loopback binds unless the
// settings written from the project's access table allow them.
const fakeSrt = `#!/bin/sh
settings=$2
shift 3
grep -Eq '"allowLocalBinding": *true' "$settings" || export FAKE_SANDBOX_NO_BIND=1
exec "$@"
`

// fakeNode stands in for the node srt is started with (sandbox.node_dir): it
// records each --import module it is given and runs the rest.
const fakeNode = `#!/bin/sh
if [ "$1" = --import ]; then echo "$2" >>"$0.imports"; shift 2; fi
exec "$@"
`

// writeFakeSandbox puts both stand-ins under c.Home and points c at them.
func writeFakeSandbox(t *testing.T, c *app.Config) {
	c.SrtPath, c.NodeDir = filepath.Join(c.Home, "fake-srt"), filepath.Join(c.Home, "fake-node")
	testkit.WriteFileMode(t, c.SrtPath, fakeSrt, 0o700)
	testkit.WriteFileMode(t, filepath.Join(c.NodeDir, "node"), fakeNode, 0o700)
}

// bindTest is a project test that needs a loopback bind; the fake sandbox
// refuses it with the message a project's go test printed in the srt sandbox.
const bindTest = `package p

import (
	"os"
	"testing"
)

// D-735: the rehearsal's tests run capped to the CPU share.
func TestShare(t *testing.T) {
	share := os.Getenv("FOREMAN_CPU_SHARE")
	for _, n := range []string{"GOMAXPROCS", "CARGO_BUILD_JOBS", "RUST_TEST_THREADS", "PYTEST_XDIST_AUTO_NUM_WORKERS"} {
		if share == "" || os.Getenv(n) != share || os.Getenv("NODE_OPTIONS") == "" {
			t.Fatalf("%s=%q, share %q", n, os.Getenv(n), share)
		}
	}
}

func TestListen(t *testing.T) {
	if os.Getenv("FAKE_SANDBOX_NO_BIND") != "" {
		t.Fatal("listen tcp 127.0.0.1:0: bind: operation not permitted")
	}
}
`

// TestRehearsalRunsL0InProjectSandbox (D-464): the onboarding rehearsal's L0
// runs under the launcher and the access table the pre-dispatch self-check
// uses, so an L0 that needs a loopback bind fails it without access.local_bind
// (the failure names that setting) and passes it with the setting.
func TestRehearsalRunsL0InProjectSandbox(t *testing.T) {
	t.Parallel()
	profiles, err := schema.LoadEmbedded()
	if err != nil {
		t.Fatal(err)
	}
	run := func(localBind bool) string {
		f, a, _, _ := kit.WorldTuned(t, &kit.ScriptQueue{}, func(c *app.Config) {
			writeFakeSandbox(t, c)
			c.Profiles, c.LocalBind, c.L0MaxProcs = profiles, localBind, 2
		})
		f.PushMain(map[string]string{"p.go": "package p\n", "p_test.go": bindTest}, "add bind test")
		report, err := a.OnboardRehearse(context.Background(), "p")
		if err != nil {
			t.Fatal(err)
		}
		return report
	}
	without := run(false)
	if !strings.Contains(without, "[失败] 基线演练") || !strings.Contains(without, "access.local_bind") {
		t.Errorf("without access.local_bind the L0 step must fail and name the setting:\n%s", without)
	}
	if with := run(true); !strings.Contains(with, "[通过] 基线演练") {
		t.Errorf("with access.local_bind the L0 step must pass:\n%s", with)
	}
}

// TestLauncherDeniesConfiguredLivePorts (D-650): a sandboxed command the daemon
// starts carries a deny for the configured live services, listening or not,
// among them the ports sandbox.deny_loopback_ports names in runtime.toml (D-652).
func TestLauncherDeniesConfiguredLivePorts(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "darwin" {
		t.Skip("seatbelt only; linux srt has its own network namespace")
	}
	profiles, err := schema.LoadEmbedded()
	if err != nil {
		t.Fatal(err)
	}
	eff := schema.Defaults()
	eff.Runtime.Sandbox.DenyLoopbackPorts = []int{19002, 19003}
	var imports string
	f, a, _, _ := kit.WorldTuned(t, &kit.ScriptQueue{}, func(c *app.Config) {
		writeFakeSandbox(t, c)
		c.Profiles, c.LocalBind = profiles, true
		c.LoopbackAddrs = schema.LoopbackAddrs(eff)
		testkit.WriteFiles(t, filepath.Join(c.Home, "config"), map[string]string{"services.toml": "[services.web]\nway = \"host\"\n" +
			"repo = \"acme/web\"\nbuild = [\"true\"]\nartifacts = [\"bin\"]\nrun = [\"./bin/web\"]\nhealth = \"http://127.0.0.1:19001/healthz\"\n"})
		imports = filepath.Join(c.NodeDir, "node.imports")
	})
	f.PushMain(map[string]string{"p.go": "package p\n"}, "add a file")
	if _, err := a.OnboardRehearse(context.Background(), "p"); err != nil {
		t.Fatal(err)
	}
	first, _, _ := strings.Cut(testkit.ReadFile(t, imports), "\n") // no file: no command carried a module
	module, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(first, "data:text/javascript;base64,"))
	if err != nil {
		t.Fatal(err)
	}
	// The module carries the profile lines it appends to srt's (D-711).
	config := regexp.MustCompile(`(?m)^const \{ lines, anchor \} = (.*);$`).FindSubmatch(module)
	if config == nil {
		t.Fatalf("no profile config in the module:\n%s", module)
	}
	var profile struct{ Lines []string }
	if err := json.Unmarshal(config[1], &profile); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"19001", "19002", "19003"} {
		rule := `(deny network-outbound (with no-report) (remote ip "localhost:` + want + `"))`
		if !slices.Contains(profile.Lines, rule) {
			t.Errorf("port %s not denied: %q", want, profile.Lines)
		}
	}
}

// TestRehearsalWarmsCacheFirst (D-484): the default branch moved after the
// last warm-up, so the project cache is not current; the rehearsal warms it
// before its L0 runs, and the cache then holds the head the rehearsal ran at
// (no wait for the daemon's next warm-up).
func TestRehearsalWarmsCacheFirst(t *testing.T) {
	t.Parallel()
	profiles, err := schema.LoadEmbedded()
	if err != nil {
		t.Fatal(err)
	}
	f, a, _, _ := kit.WorldTuned(t, &kit.ScriptQueue{}, func(c *app.Config) { c.Profiles = profiles })
	f.PushMain(map[string]string{"p.go": "package p\n"}, "move the head")
	head := f.RemoteSHA("refs/heads/" + f.TargetName())
	cache := filepath.Join(f.Home, "cache", "p")
	if launch.WarmCurrent(cache, head) {
		t.Fatal("precondition: the cache must not be warm at the new head")
	}
	if _, err := a.OnboardRehearse(context.Background(), "p"); err != nil {
		t.Fatal(err)
	}
	if !launch.WarmCurrent(cache, head) {
		t.Errorf("after the rehearsal the cache is not warm at %s (warmed %q)", head, launch.WarmedCommit(cache))
	}
}
