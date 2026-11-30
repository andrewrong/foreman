package claude

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/harness/api"
)

// test:result-check-env-runs-without-eval (D-162): FOREMAN_RESULT_CHECK is one
// executable path, so a shell runs it as the prompt says ($FOREMAN_RESULT_CHECK,
// no eval) even when the run id and the paths need quoting; the script passes
// the validator the role, run id and result file.
func TestResultCheckEnvRunsWithoutEval(t *testing.T) {
	useFakeClaude(t)
	dir := t.TempDir()
	validator := filepath.Join(dir, "my validator") // a space: the old command line needed eval
	if err := os.WriteFile(validator, []byte("#!/bin/sh\necho \"args: $*\"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	a, err := New(testLease(t), Config{ReadFile: files(promptFS()), Validator: validator})
	if err != nil {
		t.Fatal(err)
	}
	s := coderSpec()
	s.Role, s.RunDir, s.RunID = api.RoleReviewer, filepath.Join(dir, "rundir"), "R-1/S1/r'1"
	inv, err := a.BuildInvocation(s)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range inv.Files {
		if err := os.MkdirAll(filepath.Dir(f.Path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(f.Path, f.Content, os.FileMode(f.Mode)); err != nil {
			t.Fatal(err)
		}
	}
	cmd := exec.Command("/bin/sh", "-c", "$FOREMAN_RESULT_CHECK")
	cmd.Env = append(os.Environ(), ResultCheckEnv+"="+inv.Env[ResultCheckEnv])
	out, err := cmd.CombinedOutput()
	if err != nil || !strings.Contains(string(out), "args: result check --role reviewer --run-id R-1/S1/r'1") || !strings.Contains(string(out), "rundir/result.json") {
		t.Errorf("direct invocation: %v\n%s", err, out)
	}
}

// test:role-effort-reaches-argv (D-162): a role's effort from roles.toml is
// passed to the session as --effort; a run that names its own effort wins; a
// role without one passes none.
func TestRoleEffortReachesArgv(t *testing.T) {
	useFakeClaude(t)
	a, err := New(testLease(t), Config{ReadFile: files(promptFS()), Effort: map[string]string{"reviewer": "low"}})
	if err != nil {
		t.Fatal(err)
	}
	argvOf := func(role api.Role, effort string) string {
		s := coderSpec()
		s.Role, s.Effort = role, effort
		inv, err := a.BuildInvocation(s)
		if err != nil {
			t.Fatal(err)
		}
		return strings.Join(inv.Argv, " ")
	}
	if got := argvOf(api.RoleReviewer, ""); !strings.Contains(got, "--effort low") {
		t.Errorf("reviewer argv lacks --effort low: %s", got)
	}
	if got := argvOf(api.RoleReviewer, "high"); !strings.Contains(got, "--effort high") || strings.Contains(got, "--effort low") {
		t.Errorf("a run's own effort must win: %s", got)
	}
	if got := argvOf(api.RoleCoder, ""); strings.Contains(got, "--effort") {
		t.Errorf("coder has no effort configured: %s", got)
	}
}
