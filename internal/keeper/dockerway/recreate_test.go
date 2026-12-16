package dockerway_test

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/keeper/dockerway"
	"github.com/andrewrong/foreman/internal/keeper/services"
)

// test:docker-recreate-brings-current-release-up (D-474): Recreate runs one
// docker compose up -d --no-build for this service's project on the release that
// is current, with the service's env (a value naming the secrets directory
// untouched) before the keeper's own variables; it builds nothing and touches no
// other project.
func TestDockerRecreateBringsCurrentReleaseUp(t *testing.T) {
	t.Parallel()
	secret := "/secrets/web/db.dsn"
	r := newRig(t, func(s *services.Service) { s.Env = map[string]string{"MODE": "prod", "DSN_FILE": secret} })
	sha := r.commit()
	r.manual("", false)
	before := len(r.dock.composeCalls())
	if err := r.way.Recreate(context.Background(), r.svc); err != nil {
		t.Fatal(err)
	}
	calls := r.dock.composeCalls()[before:]
	if len(calls) != 1 {
		t.Fatalf("compose calls: %+v", calls)
	}
	rel := filepath.Join(r.svc.Dir, "releases", sha)
	want := "compose -p web --project-directory " + rel + " -f " + filepath.Join(rel, "compose.yaml") + " up -d --no-build"
	if got := strings.Join(calls[0].Args, " "); got != want || calls[0].Dir != rel {
		t.Fatalf("args %q dir %q", got, calls[0].Dir)
	}
	if envOf(calls[0], "MODE") != "prod" || envOf(calls[0], "DSN_FILE") != secret || envOf(calls[0], "KEEPER_SECRETS") != "/secrets" {
		t.Fatalf("env %v", calls[0].Env)
	}
}

// test:docker-recreate-fails-without-leaking-env (D-474): a compose failure or a
// service that does not settle is an error for the caller; the compose output
// is kept, but a value of the service's env in it is not.
func TestDockerRecreateFailsWithoutLeakingEnv(t *testing.T) {
	t.Parallel()
	const leak = "zq9-leak-value"
	r := newRig(t, func(s *services.Service) { s.Env = map[string]string{"MODE": leak, "EMPTY": ""} })
	r.commit()
	r.manual("", false)
	r.dock.compose = func(_ context.Context, sub string, _ dockerway.Cmd) (string, error) {
		if sub == "up" {
			return "invalid config: MODE=" + leak + " is not allowed", errors.New("exit status 1")
		}
		return "", nil
	}
	err := r.way.Recreate(context.Background(), r.svc)
	if err == nil || strings.Contains(err.Error(), leak) || !strings.Contains(err.Error(), "invalid config: MODE=") {
		t.Fatalf("error: %v", err)
	}
	r.dock.compose = nil
	r.dock.poll = func(int) []fakeC { return []fakeC{{Name: "web-1", State: "exited", WorkDir: r.svc.Dir}} }
	if err := r.way.Recreate(context.Background(), r.svc); err == nil {
		t.Fatal("an exited container settled")
	}
}

// test:docker-recreate-needs-a-deployed-release (D-474): with no current
// release there is nothing to bring up; docker is not called.
func TestDockerRecreateNeedsADeployedRelease(t *testing.T) {
	t.Parallel()
	r := newRig(t, nil)
	if err := r.way.Recreate(context.Background(), r.svc); err == nil || len(r.dock.calls) != 0 {
		t.Fatalf("error %v, docker calls %d", err, len(r.dock.calls))
	}
}
