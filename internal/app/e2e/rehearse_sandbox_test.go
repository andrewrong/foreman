package e2e

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/app"
	"github.com/andrewrong/foreman/internal/app/e2e/kit"
	"github.com/andrewrong/foreman/internal/config/schema"
	"github.com/andrewrong/foreman/internal/sandbox/launch"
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

// bindTest is a project test that needs a loopback bind; the fake sandbox
// refuses it with the message a project's go test printed in the srt sandbox.
const bindTest = `package p

import (
	"os"
	"testing"
)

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
	profiles, err := schema.LoadEmbedded()
	if err != nil {
		t.Fatal(err)
	}
	run := func(localBind bool) string {
		var srt string
		f, a, _, _ := kit.WorldTuned(t, &kit.ScriptQueue{}, func(c *app.Config) {
			srt = filepath.Join(c.Home, "fake-srt")
			if err := os.WriteFile(srt, []byte(fakeSrt), 0o700); err != nil {
				t.Fatal(err)
			}
			c.Profiles, c.SrtPath, c.LocalBind = profiles, srt, localBind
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

// TestRehearsalWarmsCacheFirst (D-484): the default branch moved after the
// last warm-up, so the project cache is not current; the rehearsal warms it
// before its L0 runs, and the cache then holds the head the rehearsal ran at
// (no wait for the daemon's next warm-up).
func TestRehearsalWarmsCacheFirst(t *testing.T) {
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
