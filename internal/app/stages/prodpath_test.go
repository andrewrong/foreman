package stages

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// test:prod-session-path-has-foreman (D-341, D-342): the PATH the session
// process really gets starts with the run's private bin directory, which holds
// foreman and the hooks' gitleaks (D-704) and nothing else, then the configured
// system directories; the stage's own Policy (which git and L0 share) is left as
// it was. Neither the term lists' paths nor the names reach the session.
func TestProdSessionPathHasForeman(t *testing.T) {
	t.Parallel()
	for waived, want := range map[bool]string{false: "foreman foreman-gitleaks", true: "foreman"} {
		s, job, out := envSession(t)
		s.Policy.Path, s.SecretScanWaived = "/usr/bin", waived
		env := startEnv(t, s, job, out)
		got := ""
		for _, line := range strings.Split(env, "\n") {
			if v, ok := strings.CutPrefix(line, "PATH="); ok {
				got = v
			}
		}
		if strings.Contains(env, "terms") {
			t.Errorf("the session environment names a term list:\n%s", env)
		}
		dir, err := filepath.EvalSymlinks(filepath.Join(job.RunDir, SessionBinDir)) // the policy resolves PATH entries
		if err != nil {
			t.Fatal(err)
		}
		if got != dir+":/usr/bin" {
			t.Errorf("session PATH = %q, want %q", got, dir+":/usr/bin")
		}
		ents, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		var names []string
		for _, e := range ents {
			names = append(names, e.Name())
		}
		if strings.Join(names, " ") != want {
			t.Errorf("waived %v: session bin dir = %v, want %s", waived, names, want)
		}
		if s.Policy.Path != "/usr/bin" {
			t.Errorf("stage policy PATH = %q, want it unchanged", s.Policy.Path)
		}
	}
}
