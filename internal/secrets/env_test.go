package secrets

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestProdDsnFromServiceSecret drives PR-10: a value is read from a service's
// env file by (dir, file, key) with the file checks of D-026, the documented
// KEY=VALUE format and errors that never carry a value.
func TestProdDsnFromServiceSecret(t *testing.T) {
	const val = "postgres://app" + ":pw-SECRETVALUE@127.0.0." + "1:5432/db" // gitleaks:allow fake test value
	env := strings.Join([]string{
		"# comment",
		"",
		"no equals sign",
		"  OTHER = first  ",
		"DATABASE_URL=" + val,
		"QUOTED=\"" + val + "\"",
		"MIXED=\"" + val + "'",
		"export EXPORTED=" + val,
		"EXPANDED=${HOME}/x",
		"DUP=one",
		"DUP=two",
		"PADDED  =  spaced value  ",
		"EQ=a=b=c",
	}, "\n") + "\n"

	cases := []struct{ key, want string }{
		{"DATABASE_URL", val},
		{"QUOTED", val},
		{"MIXED", "\"" + val + "'"},
		{"EXPANDED", "${HOME}/x"},
		{"DUP", "two"},
		{"PADDED", "spaced value"},
		{"OTHER", "first"},
		{"EQ", "a=b=c"},
	}
	for _, c := range cases {
		dir := mkdir(t, 0o700)
		put(t, dir, "svc.env", env, 0o600)
		got, err := ReadEnvKey(dir, "svc.env", c.key)
		if err != nil || got.Reveal() != c.want {
			t.Errorf("key %s: got %q, %v; want %q", c.key, got.Reveal(), err, c.want)
		}
	}

	t.Run("export prefix is not understood", func(t *testing.T) {
		dir := mkdir(t, 0o700)
		put(t, dir, "svc.env", env, 0o600)
		if _, err := ReadEnvKey(dir, "svc.env", "EXPORTED"); !errors.Is(err, ErrEnvKey) {
			t.Fatalf("err = %v, want ErrEnvKey", err)
		}
	})
	t.Run("comment and bare lines are not keys", func(t *testing.T) {
		dir := mkdir(t, 0o700)
		put(t, dir, "svc.env", env, 0o600)
		for _, k := range []string{"# comment", "no equals sign", "NOPE"} {
			if _, err := ReadEnvKey(dir, "svc.env", k); !errors.Is(err, ErrEnvKey) {
				t.Errorf("key %q: err = %v, want ErrEnvKey", k, err)
			}
		}
	})
	t.Run("errors never carry values", func(t *testing.T) {
		dir := mkdir(t, 0o700)
		p := put(t, dir, "svc.env", env, 0o600)
		_, errKey := ReadEnvKey(dir, "svc.env", "NOPE")
		_ = os.Chmod(p, 0o644)
		_, errMode := ReadEnvKey(dir, "svc.env", "DATABASE_URL")
		_, errFile := ReadEnvKey(dir, "missing.env", "DATABASE_URL")
		for _, err := range []error{errKey, errMode, errFile} {
			if err == nil || strings.Contains(err.Error(), "SECRETVALUE") {
				t.Errorf("err = %v: want an error without values", err)
			}
		}
		if !errors.Is(errMode, ErrMode) {
			t.Errorf("mode error = %v, want ErrMode", errMode)
		}
	})
	t.Run("file checks", func(t *testing.T) {
		dir := mkdir(t, 0o700)
		good := put(t, dir, "svc.env", env, 0o600)
		if err := os.Symlink(good, filepath.Join(dir, "link.env")); err != nil {
			t.Fatal(err)
		}
		if _, err := ReadEnvKey(dir, "link.env", "DUP"); !errors.Is(err, ErrSymlink) {
			t.Errorf("symlink: err = %v, want ErrSymlink", err)
		}
		if _, err := ReadEnvKey(dir, "../svc.env", "DUP"); !errors.Is(err, ErrBadName) {
			t.Errorf("path in file: err = %v, want ErrBadName", err)
		}
		loose := mkdir(t, 0o755)
		put(t, loose, "svc.env", env, 0o600)
		if _, err := ReadEnvKey(loose, "svc.env", "DUP"); !errors.Is(err, ErrDirMode) {
			t.Errorf("loose dir: err = %v, want ErrDirMode", err)
		}
	})
}
