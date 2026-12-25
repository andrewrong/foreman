package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/testkit"
)

const renameSvc = appService + `migrate = ["sh", "-c", ". $CREW_SECRETS/$CREW_SERVICE.env; echo ${CREW_SERVICE_DIR} $CREW_SERVICES_X $XCREW_IMAGE"]
# old: $CREW_IMAGE in a comment stays
`

const renameEnv = "CREW_SECRETS=/srv/secrets\nCREW_SERVICE_DIR=/srv/web\nCREW_SERVICES_X=keep\n# CREW_IMAGE note\n"

func renameRun(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	var out, errb bytes.Buffer
	code := run(append([]string{"config", "rename-crew"}, args...), &out, &errb)
	return code, out.String(), errb.String()
}

func readFile(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// test:config-rename-crew-rewrites-legacy-names (D-617): `foreman config
// rename-crew` is a dry run that prints file:line old -> new and touches
// nothing; --apply rewrites only whole CREW_SECRETS/SERVICE/SERVICE_DIR/IMAGE
// tokens in services.toml and config/env/*.env (not lookalikes, not comment
// lines), keeps file modes, backs the originals up and audits; a second run
// is a no-op.
func TestConfigRenameCrewRewritesLegacyNames(t *testing.T) {
	home := keeperHome(t, renameSvc)
	t.Setenv("FOREMAN_HOME", home)
	svc := filepath.Join(home, "config", "services.toml")
	env := filepath.Join(home, "config", "env", "web.env")
	testkit.WriteFile(t, env, renameEnv)
	if err := os.Chmod(env, 0o640); err != nil {
		t.Fatal(err)
	}

	code, out, errb := renameRun(t)
	if code != 0 {
		t.Fatalf("dry run exit %d %q", code, errb)
	}
	for _, want := range []string{"services.toml:", "CREW_SECRETS", "KEEPER_SECRETS", "web.env:1", "web.env:2", "CREW_SERVICE_DIR"} {
		if !strings.Contains(out, want) {
			t.Errorf("dry run lacks %q:\n%s", want, out)
		}
	}
	if readFile(t, svc) != renameSvc || readFile(t, env) != renameEnv {
		t.Fatal("dry run changed files")
	}

	code, out, errb = renameRun(t, "--apply")
	if code != 0 {
		t.Fatalf("apply exit %d %q %q", code, out, errb)
	}
	wantSvc := strings.NewReplacer("$CREW_SECRETS/$CREW_SERVICE.env", "$KEEPER_SECRETS/$KEEPER_SERVICE.env", "${CREW_SERVICE_DIR}", "${KEEPER_SERVICE_DIR}").Replace(renameSvc)
	wantEnv := "KEEPER_SECRETS=/srv/secrets\nKEEPER_SERVICE_DIR=/srv/web\nCREW_SERVICES_X=keep\n# CREW_IMAGE note\n"
	if got := readFile(t, svc); got != wantSvc {
		t.Errorf("services.toml:\n%s\nwant:\n%s", got, wantSvc)
	}
	if got := readFile(t, env); got != wantEnv {
		t.Errorf("web.env:\n%s\nwant:\n%s", got, wantEnv)
	}
	if st, err := os.Stat(env); err != nil || st.Mode().Perm() != 0o640 {
		t.Errorf("env mode %v %v, want 0640", st, err)
	}
	if !strings.Contains(out, "foreman restart") {
		t.Errorf("apply output lacks the reload step:\n%s", out)
	}
	baks, _ := filepath.Glob(filepath.Join(home, "keeper", "configedits", "backups", "rename-crew-*", "services.toml"))
	if len(baks) != 1 || readFile(t, baks[0]) != renameSvc {
		t.Fatalf("services.toml backup: %v", baks)
	}
	if b, _ := filepath.Glob(filepath.Join(filepath.Dir(baks[0]), "env", "web.env")); len(b) != 1 || readFile(t, b[0]) != renameEnv {
		t.Errorf("env backup: %v", b)
	}
	if a := readFile(t, filepath.Join(home, "keeper", "config-edits.jsonl")); !strings.Contains(a, "rename-crew") {
		t.Errorf("audit line missing: %q", a)
	}

	code, out, errb = renameRun(t, "--apply")
	if code != 0 || strings.Contains(out, "->") || readFile(t, svc) != wantSvc || readFile(t, env) != wantEnv {
		t.Errorf("second run not a no-op: %d %q %q", code, out, errb)
	}
	if again, _ := filepath.Glob(filepath.Join(home, "keeper", "configedits", "backups", "rename-crew-*")); len(again) != 1 {
		t.Errorf("second run made a backup: %v", again)
	}
}

// test:config-rename-crew-refuses-invalid-result (D-617): when the rewritten
// services.toml does not load, --apply writes nothing, not even the env files.
func TestConfigRenameCrewRefusesInvalidResult(t *testing.T) {
	bad := strings.Replace(renameSvc, `way = "host"`, `way = "bogus"`, 1)
	home := keeperHome(t, bad)
	t.Setenv("FOREMAN_HOME", home)
	env := filepath.Join(home, "config", "env", "web.env")
	testkit.WriteFile(t, env, renameEnv)
	code, _, errb := renameRun(t, "--apply")
	if code == 0 || errb == "" || strings.Contains(errb, "usage") {
		t.Fatalf("exit %d err %q, want refusal", code, errb)
	}
	if readFile(t, filepath.Join(home, "config", "services.toml")) != bad || readFile(t, env) != renameEnv {
		t.Error("files changed despite the refusal")
	}
	if _, err := os.Stat(filepath.Join(home, "keeper", "configedits", "backups")); err == nil {
		t.Error("backup made despite the refusal")
	}
}
