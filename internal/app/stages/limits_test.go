package stages

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/harness/api"
	"github.com/andrewrong/foreman/internal/resource/gate"
	"github.com/andrewrong/foreman/internal/sandbox/launch"
)

// niceDump is an adapter whose process writes its own nice value to a file.
type niceDump struct {
	envDump
	out string
}

func (n niceDump) BuildInvocation(api.RunSpec) (api.Invocation, error) {
	return api.Invocation{Argv: []string{"/bin/sh", "-c", `/bin/ps -o nice= -p $$ > ` + n.out}, Timeout: time.Minute}, nil
}

// D-443: Session.Limits reaches the launcher, so the model process of a Run
// starts at the configured nice value.
func TestSessionLimitsNiceReachesTheProcess(t *testing.T) {
	t.Parallel()
	s, job, out := prodSession(t, nil)
	s.Limits = launch.Limits{Nice: 10}
	s.NewAdapter = func(api.Role, *gate.Lease) (api.Adapter, error) { return niceDump{out: out}, nil }
	h, err := s.Start(context.Background(), job, func() error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	<-h.(*launch.Handle).Done()
	got, _ := os.ReadFile(out)
	if strings.TrimSpace(string(got)) != "10" {
		t.Fatalf("session nice = %q, want 10", got)
	}
}
