package testkit

import (
	"crypto/sha256"
	"encoding/base64"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// WriteFile writes body at path (mode 0600), creating parent directories, and
// fails the test on any error.
func WriteFile(t testing.TB, path, body string) {
	t.Helper()
	WriteFileMode(t, path, body, 0o600)
}

// WriteFileMode is WriteFile with an explicit file mode (scripts need 0755).
func WriteFileMode(t testing.TB, path, body string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), mode); err != nil {
		t.Fatal(err)
	}
}

// FakeSecret is a made-up credential and the source line that assigns it, which
// gitleaks' generic-api-key rule rejects. Built at run time, so no scan of this
// repository flags the source.
func FakeSecret() (value, line string) {
	sum := sha256.Sum256([]byte("foreman fake credential"))
	value = base64.RawURLEncoding.EncodeToString(sum[:])
	return value, "api_" + `key = "` + value + `"` + "\n"
}

// FakeToken is a made-up string in GitHub's token format, built at run time.
func FakeToken() string {
	sum := sha256.Sum256([]byte("foreman fake token"))
	return "gh" + "p_" + strings.NewReplacer("-", "a", "_", "b").Replace(base64.RawURLEncoding.EncodeToString(sum[:])[:36])
}

// WriteFiles writes every name (slash-separated, relative to dir) with its body.
func WriteFiles(t testing.TB, dir string, files map[string]string) {
	t.Helper()
	names := make([]string, 0, len(files))
	for name := range files {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		WriteFile(t, filepath.Join(dir, filepath.FromSlash(name)), files[name])
	}
}

// Mkdir creates dir and any parents (mode 0755), failing the test on error.
func Mkdir(t testing.TB, dir string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
}

// ReadFile returns the contents of path, failing the test on error.
func ReadFile(t testing.TB, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// ShortRoot is the directory the short-path helpers use, and the one a test
// that calls os.MkdirTemp itself must use instead of "/tmp" (D-514, D-529):
// the exported tmp_root (FOREMAN_TMP_ROOT) when it is an existing directory,
// else a mounted RAM_ROOT of at most 13 bytes, else /tmp. It repeats
// shorttmp.TestRoot because testkit may not import another module.
func ShortRoot() string {
	if r := os.Getenv("FOREMAN_TMP_ROOT"); r != "" && isDir(r) {
		return r
	}
	if r := os.Getenv("RAM_ROOT"); r != "" && len(r) <= 13 && isDir(r) {
		return r
	}
	return "/tmp"
}

func isDir(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && fi.IsDir()
}

// ShortDir makes a temp directory directly under /tmp (or tmp_root, D-514), removed when the test
// ends. t.TempDir paths are too long for unix sockets on macOS.
func ShortDir(t testing.TB, prefix string) string {
	t.Helper()
	d, err := os.MkdirTemp(ShortRoot(), prefix)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(d) })
	return d
}

// TinyDir makes a directory directly under /tmp whose real path is short (about 15
// bytes), so a short TMPDIR (policy.MaxShortTmpLen) fits inside it. It is removed
// when the test ends.
func TinyDir(t testing.TB) string {
	t.Helper()
	root, err := filepath.EvalSymlinks(ShortRoot())
	if err != nil {
		t.Fatal(err)
	}
	for range 50 {
		d := filepath.Join(root, "t"+strconv.FormatInt(rand.Int64N(36*36*36*36), 36))
		if err := os.Mkdir(d, 0o700); err == nil {
			t.Cleanup(func() { os.RemoveAll(d) })
			return d
		}
	}
	t.Fatal("TinyDir: no free name under /tmp")
	return ""
}

// gitEnv is the environment for test git runs: the caller's environment minus
// every GIT_* variable, with global and system config switched off so the
// result does not depend on the developer's machine.
func gitEnv() []string {
	var env []string
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "GIT_") {
			env = append(env, kv)
		}
	}
	return append(env, "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1")
}

// Git runs git in dir with a fixed noreply identity, signing and hooks off,
// and a clean environment; it returns trimmed combined output and fails the
// test on a non-zero exit.
func Git(t testing.TB, dir string, args ...string) string {
	t.Helper()
	full := append([]string{"-c", "user.name=t", "-c", "user.email=t@users.noreply.example",
		"-c", "commit.gpgsign=false", "-c", "core.hooksPath=/dev/null"}, args...)
	cmd := exec.Command("git", full...)
	cmd.Dir = dir
	cmd.Env = gitEnv()
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// InitRepo runs `git init` with default branch main in dir.
func InitRepo(t testing.TB, dir string) {
	t.Helper()
	Git(t, dir, "init", "-q", "-b", "main")
}

// CommitAll stages everything in dir, commits it with message msg (allowing an
// empty commit) and returns the new commit's full SHA.
func CommitAll(t testing.TB, dir, msg string) string {
	t.Helper()
	Git(t, dir, "add", "-A")
	Git(t, dir, "commit", "-q", "--allow-empty", "-m", msg)
	return Git(t, dir, "rev-parse", "HEAD")
}

// NewRepo makes a temp repository on branch main whose single commit "init"
// holds files (slash-separated names).
func NewRepo(t testing.TB, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	WriteFiles(t, dir, files)
	InitRepo(t, dir)
	CommitAll(t, dir, "init")
	return dir
}

// EnvValue is the value of name in a KEY=VALUE environment list, or "" when it
// is not set.
func EnvValue(env []string, name string) string {
	for _, kv := range env {
		if v, ok := strings.CutPrefix(kv, name+"="); ok {
			return v
		}
	}
	return ""
}
