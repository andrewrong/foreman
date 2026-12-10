package schema

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// D-362: notify.idle_after defaults to 3h, comes from the file when set and a
// negative value is refused.
func TestIdleAfterConfig(t *testing.T) {
	if got := time.Duration(Defaults().Notify.IdleAfter); got != 3*time.Hour {
		t.Fatalf("default idle_after = %v, want 3h", got)
	}
	home := t.TempDir()
	writeOwner(t, home, nil)
	write(t, home, NotifyFile, "idle_after = \"90m\"\n")
	e, err := Load(home)
	if err != nil {
		t.Fatal(err)
	}
	if got := time.Duration(e.Notify.IdleAfter); got != 90*time.Minute {
		t.Fatalf("idle_after from the file = %v, want 90m", got)
	}
	write(t, home, NotifyFile, "idle_after = \"-1h\"\n")
	if _, err := Load(home); err == nil {
		t.Fatal("a negative idle_after was accepted")
	}
}

// D-362 / CF-11: the GitHub poll intervals default to 60s, 180s after 15m, come
// from runtime.toml, and a slow interval below the normal one is refused.
func TestPollIntervalConfig(t *testing.T) {
	p := Defaults().Runtime.Pipeline
	if time.Duration(p.PollInterval) != 60*time.Second || time.Duration(p.PollSlowInterval) != 180*time.Second || time.Duration(p.PollSlowAfter) != 15*time.Minute {
		t.Fatalf("defaults %v / %v / %v, want 60s / 180s / 15m", time.Duration(p.PollInterval), time.Duration(p.PollSlowInterval), time.Duration(p.PollSlowAfter))
	}
	home := t.TempDir()
	withPipeline(t, home, "poll_interval = \"20s\"\npoll_slow_interval = \"40s\"\npoll_slow_after = \"5m\"\n")
	e, err := Load(home)
	if err != nil {
		t.Fatal(err)
	}
	if time.Duration(e.Runtime.Pipeline.PollInterval) != 20*time.Second || time.Duration(e.Runtime.Pipeline.PollSlowInterval) != 40*time.Second || time.Duration(e.Runtime.Pipeline.PollSlowAfter) != 5*time.Minute {
		t.Fatalf("from the file: %+v", e.Runtime.Pipeline)
	}
	withPipeline(t, home, "poll_interval = \"60s\"\npoll_slow_interval = \"30s\"\n")
	if _, err := Load(home); err == nil {
		t.Fatal("a slow interval below the normal one was accepted")
	}
}

// D-371: pipeline.base_poll_interval is 5m, configurable within [1m, 24h].
func TestBasePollInterval(t *testing.T) {
	home := t.TempDir()
	withPipeline(t, home, "")
	e, err := Load(home)
	if err != nil || e.Runtime.Pipeline.BasePollInterval.D() != 5*time.Minute {
		t.Fatalf("default: %v, %v; want 5m", e, err)
	}
	withPipeline(t, home, "base_poll_interval = \"20m\"\n")
	if e, err = Load(home); err != nil || e.Runtime.Pipeline.BasePollInterval.D() != 20*time.Minute {
		t.Fatalf("from the file: %v", err)
	}
	for _, bad := range []string{"30s", "25h"} {
		withPipeline(t, home, "base_poll_interval = \""+bad+"\"\n")
		if _, err := Load(home); err == nil || !strings.Contains(err.Error(), "base_poll_interval") {
			t.Errorf("%s: %v, want a base_poll_interval error", bad, err)
		}
	}
}

// withPipeline writes the owner files and appends a [pipeline] table to runtime.toml.
func withPipeline(t *testing.T, home, body string) {
	t.Helper()
	writeOwner(t, home, nil)
	p := filepath.Join(home, Dir, RuntimeFile)
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, append(b, []byte("[pipeline]\n"+body)...), 0o600); err != nil {
		t.Fatal(err)
	}
}
