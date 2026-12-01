package check

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/sandbox/launch"
	"github.com/andrewrong/foreman/internal/spec/model"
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

// test:check-toolchain-error-own-change (D-183): a toolchain error caused by
// the step's own mise config edit is check_fail with the error text; with the
// config untouched, or a base that does not resolve either, it stays an error
// (needs_action for ErrToolchain) that keeps the error text.
func TestCheckToolchainErrorOwnChange(t *testing.T) {
	for _, sentinel := range []error{launch.ErrToolchain, launch.ErrMiseEnv} {
		t.Run("own edit "+sentinel.Error(), func(t *testing.T) {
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
	t.Run("config untouched", func(t *testing.T) {
		w := newWorldSeeded(t, nil, map[string]string{"mise.toml": "[tools]\nbad = \"1\"\n"})
		w.env.Toolchain = badToolchain{launch.ErrToolchain}
		w.commit(map[string]string{"sum.go": sumGo("a + b")})
		_, err := Run(context.Background(), w.env, w.req())
		if err == nil || !strings.Contains(err.Error(), "bad@1 is declared in mise.toml") {
			t.Fatalf("err %v, want needs_action with the error text", err)
		}
	})
	t.Run("base broken too", func(t *testing.T) {
		w := newWorldSeeded(t, nil, map[string]string{"mise.toml": "[tools]\nbad = \"1\"\n"})
		w.env.Toolchain = badToolchain{launch.ErrToolchain}
		w.commit(map[string]string{"sum.go": sumGo("a + b"), "mise.toml": "[tools]\nbad = \"2\"\n"})
		ev, err := Run(context.Background(), w.env, w.req())
		if err == nil || ev.Name == model.EventCheckFail {
			t.Fatalf("event %+v err %v, want the error kept", ev, err)
		}
	})
}
