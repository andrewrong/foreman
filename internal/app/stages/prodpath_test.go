package stages

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/andrewrong/foreman/internal/harness/api"
	"github.com/andrewrong/foreman/internal/pipeline/sched"
	"github.com/andrewrong/foreman/internal/resource/gate"
	"github.com/andrewrong/foreman/internal/sandbox/launch"
	ctxmd "github.com/andrewrong/foreman/internal/stage/context"
)

// test:prod-session-path-has-foreman (D-341): the PATH the session process
// really gets starts with the directory of the foreman executable (so
// `foreman prod` resolves) and keeps the configured system directories; the
// stage's own Policy (which git and L0 share) is left as it was.
func TestProdSessionPathHasForeman(t *testing.T) {
	t.Parallel()
	s, job, out := prodSession(t, &fakeSocks{})
	s.NewAdapter = func(api.Role, *gate.Lease) (api.Adapter, error) { return envDump{out, "PATH"}, nil }
	exe, err := launch.SelfExe()
	if err != nil {
		t.Fatal(err)
	}
	h, err := s.Start(context.Background(), job, func() error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	<-h.(*launch.Handle).Done()
	got, _ := os.ReadFile(out)
	dir, err := filepath.EvalSymlinks(filepath.Dir(exe)) // the policy resolves PATH entries
	if err != nil {
		t.Fatal(err)
	}
	if want := dir + ":/usr/bin"; string(got) != want {
		t.Errorf("session PATH = %q, want %q", got, want)
	}
	if s.Policy.Path != "/usr/bin" {
		t.Errorf("stage policy PATH = %q, want it unchanged", s.Policy.Path)
	}
}

// promptSpy is an adapter that records the prompt file the harness is given.
type promptSpy struct {
	envDump
	mu  *sync.Mutex
	got *string
}

func (p promptSpy) BuildInvocation(spec api.RunSpec) (api.Invocation, error) {
	b, err := os.ReadFile(spec.PromptFiles[0])
	if err != nil {
		return api.Invocation{}, err
	}
	p.mu.Lock()
	*p.got = string(b)
	p.mu.Unlock()
	return p.envDump.BuildInvocation(spec)
}

// test:prod-prompts-name-foreman-prod (D-341): the prompt a coder and a
// reviewer session hand to the harness tells the model that foreman prod exists
// and that FOREMAN_PROD_UNAVAILABLE means do not retry.
func TestProdPromptsNameForemanProd(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		role   string
		prompt string
	}{{sched.RoleCoder, ctxmd.CoderPrompt()}, {sched.RoleReviewer, ctxmd.ReviewerPrompt()}} {
		s, job, out := prodSession(t, &fakeSocks{})
		var mu sync.Mutex
		var seen string
		s.Prompt = tc.prompt
		job.Role = tc.role
		s.NewAdapter = func(api.Role, *gate.Lease) (api.Adapter, error) {
			return promptSpy{envDump{out, "PATH"}, &mu, &seen}, nil
		}
		h, err := s.Start(context.Background(), job, func() error { return nil })
		if err != nil {
			t.Fatal(err)
		}
		<-h.(*launch.Handle).Done()
		mu.Lock()
		for _, want := range []string{"foreman prod", "FOREMAN_PROD_UNAVAILABLE"} {
			if !strings.Contains(seen, want) {
				t.Errorf("%s prompt given to the harness lacks %q", tc.role, want)
			}
		}
		mu.Unlock()
	}
}
