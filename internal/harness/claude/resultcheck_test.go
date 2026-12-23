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

// test:model-map-reaches-session-env (D-582): the alias mapping from
// runtime.toml [models] is in the environment of every pipeline session, next
// to a role's own full model id on --model (which keeps working).
func TestModelMapReachesSessionEnv(t *testing.T) {
	useFakeClaude(t)
	mapped := map[string]string{"ANTHROPIC_DEFAULT_OPUS_MODEL": "claude-opus-5-6"}
	a, err := New(testLease(t), Config{ReadFile: files(promptFS()), ModelEnv: mapped})
	if err != nil {
		t.Fatal(err)
	}
	s := coderSpec()
	s.Model = "claude-sonnet-5-6"
	inv, err := a.BuildInvocation(s)
	if err != nil {
		t.Fatal(err)
	}
	if inv.Env["ANTHROPIC_DEFAULT_OPUS_MODEL"] != "claude-opus-5-6" {
		t.Errorf("env lacks the opus mapping: %v", inv.Env)
	}
	if !strings.Contains(strings.Join(inv.Argv, " "), "--model claude-sonnet-5-6") {
		t.Errorf("a role's full model id must stay on --model: %v", inv.Argv)
	}
	bare, err := New(testLease(t), Config{ReadFile: files(promptFS())})
	if err != nil {
		t.Fatal(err)
	}
	inv, err = bare.BuildInvocation(coderSpec())
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := inv.Env["ANTHROPIC_DEFAULT_OPUS_MODEL"]; ok {
		t.Errorf("no [models] must set no variable: %v", inv.Env)
	}
}
