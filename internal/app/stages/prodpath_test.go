package stages

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/harness/api"
	"github.com/andrewrong/foreman/internal/resource/gate"
	"github.com/andrewrong/foreman/internal/sandbox/launch"
)

// test:prod-session-path-has-foreman (D-341, D-342): the PATH the session
// process really gets starts with the run's private bin directory, which holds
// foreman and nothing else, then the configured system directories; the
// stage's own Policy (which git and L0 share) is left as it was.
func TestProdSessionPathHasForeman(t *testing.T) {
	t.Parallel()
	s, job, out := envSession(t)
	s.NewAdapter = func(api.Role, *gate.Lease) (api.Adapter, error) { return envDump{out: out}, nil }
	s.Policy.Path = "/usr/bin"
	h, err := s.Start(context.Background(), job, func() error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	<-h.(*launch.Handle).Done()
	env, _ := os.ReadFile(out)
	got := ""
	for _, line := range strings.Split(string(env), "\n") {
		if v, ok := strings.CutPrefix(line, "PATH="); ok {
			got = v
		}
	}
	dir, err := filepath.EvalSymlinks(filepath.Join(job.RunDir, SessionBinDir)) // the policy resolves PATH entries
	if err != nil {
		t.Fatal(err)
	}
	if want := dir + ":/usr/bin"; got != want {
		t.Errorf("session PATH = %q, want %q", got, want)
	}
	ents, err := os.ReadDir(dir)
	if err != nil || len(ents) != 1 || ents[0].Name() != "foreman" {
		t.Errorf("session bin dir = %v (%v), want only foreman", ents, err)
	}
	if s.Policy.Path != "/usr/bin" {
		t.Errorf("stage policy PATH = %q, want it unchanged", s.Policy.Path)
	}
}
