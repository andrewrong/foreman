package check

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/andrewrong/foreman/internal/sandbox/launch"
	"github.com/andrewrong/foreman/internal/spec/model"
	"github.com/andrewrong/foreman/internal/testkit"
	"github.com/andrewrong/foreman/internal/workspace/integrate"
)

// badToolchain fails for a directory whose mise.toml declares "bad".
type badToolchain struct{ sentinel error }

func (b badToolchain) Toolchain(_ context.Context, dir string) (launch.Toolchain, error) {
	raw, _ := os.ReadFile(filepath.Join(dir, "mise.toml"))
	if strings.Contains(string(raw), "bad") {
		return launch.Toolchain{}, fmt.Errorf("%w: bad@1 is declared in mise.toml but not installed", b.sentinel)
	}
	return launch.Toolchain{}, nil
}

// longToolchain fails with a long error of 3-byte runes and one invalid byte.
type longToolchain struct{ prefix string }

func (l longToolchain) Toolchain(_ context.Context, dir string) (launch.Toolchain, error) {
	raw, _ := os.ReadFile(filepath.Join(dir, "mise.toml"))
	if strings.Contains(string(raw), "bad") {
		return launch.Toolchain{}, fmt.Errorf("%w: %s\xff%s", launch.ErrToolchain, l.prefix, strings.Repeat("工具", 600))
	}
	return launch.Toolchain{}, nil
}

func checkLongFinding(t *testing.T, prefix string) {
	t.Helper()
	w := newWorld(t)
	w.env.Toolchain = longToolchain{prefix: prefix}
	w.commit(map[string]string{"sum.go": sumGo("a + b"), "mise.toml": "[tools]\nbad = \"1\"\n"})
	ev, err := Run(context.Background(), w.env, w.req())
	if err != nil || ev.Name != model.EventCheckFail {
		t.Fatalf("prefix %q: event %+v err %v", prefix, ev, err)
	}
	if !utf8.ValidString(ev.LogTail) {
		t.Errorf("prefix %q: the finding is not valid UTF-8", prefix)
	}
	if !strings.Contains(ev.LogTail, "(cut)") {
		t.Errorf("prefix %q: the long error was not cut", prefix)
	}
}

// test:check-toolchain-error-own-change (D-183): a toolchain error caused by
// the step's own mise config edit is check_fail with the error text; with the
// config untouched, or a base that does not resolve either, it stays an error
// (needs_action for ErrToolchain) that keeps the error text.
func TestCheckToolchainErrorOwnChange(t *testing.T) {
	t.Parallel()
	for _, sentinel := range []error{launch.ErrToolchain, launch.ErrMiseEnv} {
		t.Run("own edit "+sentinel.Error(), func(t *testing.T) {
			t.Parallel()
			w := newWorld(t)
			w.env.Toolchain = badToolchain{sentinel}
			w.commit(map[string]string{"sum.go": sumGo("a + b"), "mise.toml": "[tools]\nbad = \"1\"\n"})
			ev, err := Run(context.Background(), w.env, w.req())
			if err != nil || ev.Name != model.EventCheckFail || len(ev.FailingTests) != 1 || ev.FailingTests[0] != ToolchainFailure {
				t.Fatalf("event %+v err %v, want check_fail %q", ev, err, ToolchainFailure)
			}
			for _, want := range []string{"bad@1 is declared in mise.toml", "foremand does not install tools", "access_request"} {
				if !strings.Contains(ev.LogTail, want) {
					t.Errorf("finding lacks %q:\n%s", want, ev.LogTail)
				}
			}
			if ev.Head == "" {
				t.Error("event has no head")
			}
		})
	}
	t.Run("long multibyte error stays valid UTF-8", func(t *testing.T) {
		t.Parallel()
		// The prefixes shift the 1500-byte cut over every offset of a 3-byte rune.
		for _, prefix := range []string{"", "x", "xx"} {
			checkLongFinding(t, prefix)
		}
	})
	t.Run("config untouched", func(t *testing.T) {
		t.Parallel()
		w := newWorldSeeded(t, nil, map[string]string{"mise.toml": "[tools]\nbad = \"1\"\n"})
		w.env.Toolchain = badToolchain{launch.ErrToolchain}
		w.commit(map[string]string{"sum.go": sumGo("a + b")})
		_, err := Run(context.Background(), w.env, w.req())
		if err == nil || !strings.Contains(err.Error(), "bad@1 is declared in mise.toml") {
			t.Fatalf("err %v, want needs_action with the error text", err)
		}
	})
	t.Run("base broken too", func(t *testing.T) {
		t.Parallel()
		w := newWorldSeeded(t, nil, map[string]string{"mise.toml": "[tools]\nbad = \"1\"\n"})
		w.env.Toolchain = badToolchain{launch.ErrToolchain}
		w.commit(map[string]string{"sum.go": sumGo("a + b"), "mise.toml": "[tools]\nbad = \"2\"\n"})
		ev, err := Run(context.Background(), w.env, w.req())
		if err == nil || ev.Name == model.EventCheckFail {
			t.Fatalf("event %+v err %v, want the error kept", ev, err)
		}
	})
}

// rustToolchain stands in for mise resolving a rust project.
type rustToolchain struct{ rustup string }

func (r rustToolchain) Toolchain(context.Context, string) (launch.Toolchain, error) {
	return launch.Toolchain{Read: []string{r.rustup}, Env: map[string]string{"RUSTUP_HOME": r.rustup}}, nil
}

// D-346: the L0 sandbox of a rust project can read the toolchain's rustup home,
// the command gets RUSTUP_HOME, and CARGO_HOME is the Run's cache.
func TestCheckSandboxCarriesToolchainEnv(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	rustup := filepath.Join(w.root, "rustup")
	testkit.Mkdir(t, rustup)
	rustup, _ = filepath.EvalSymlinks(rustup) // mise reports real paths (D-085)
	w.env.Toolchain = rustToolchain{rustup: rustup}
	w.env.Policy.LangCaches = map[string]string{"CARGO_HOME": "cargo"}
	w.commit(map[string]string{"sum.go": sumGo("a + b"), "mise.toml": "[tools]\nrust = \"stable\"\n"})
	head, _ := w.git.Line(context.Background(), w.sess.Dir, "rev-parse", "HEAD")
	r := w.req()
	if _, err := w.env.Integ.FetchFromSession(context.Background(), r.SessionRepo, r.SessionBranch, integrate.StepRefPrefix+"steps/"+r.StepID); err != nil {
		t.Fatal(err)
	}
	pol, cleanup, err := sandboxFor(context.Background(), w.env, r.RunID, r.RunDir, "l0", head, true, false)
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	env := strings.Join(pol.Env(), "\n")
	if !strings.Contains(env, "RUSTUP_HOME="+rustup+"\n") && !strings.HasSuffix(env, "RUSTUP_HOME="+rustup) {
		t.Errorf("RUSTUP_HOME missing from the command env:\n%s", env)
	}
	if !strings.Contains(env, "CARGO_HOME="+pol.LangCache("cargo")) {
		t.Errorf("CARGO_HOME is not the Run cache:\n%s", env)
	}
	if !slices.Contains(pol.AllowReadPaths(), rustup) {
		t.Errorf("rustup home not readable: %v", pol.AllowReadPaths())
	}
}
