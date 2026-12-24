package main

import (
	"bytes"
	"context"
	"github.com/andrewrong/foreman/internal/cli/clitest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/api/server"
	"github.com/andrewrong/foreman/internal/testkit"
)

// D-110 3: the commands talk to the daemon's socket; without a daemon they
// refuse and change nothing.
func TestRunCommandsOverSocket(t *testing.T) {
	home := shortHome(t)
	t.Setenv("FOREMAN_HOME", home)
	t.Setenv("FOREMAN_CALLER", "") // the owner's own terminal (D-387)
	testkit.Mkdir(t, filepath.Join(home, "db"))

	var out, errb bytes.Buffer
	if code := run([]string{"resume", "R-x-1"}, &out, &errb); code != 1 || !strings.Contains(errb.String(), "not running") {
		t.Errorf("without a daemon: code %d, stderr %q", code, errb.String())
	}

	var calls []string
	src := server.Source{
		Resume: func(_ context.Context, r, reason string) (string, error) {
			calls = append(calls, "resume "+r+"|"+reason)
			return "已继续 " + r, nil
		},
		Cancel: func(_ context.Context, r string) (string, error) {
			calls = append(calls, "cancel "+r)
			return "已取消 " + r, nil
		},
		Answer: func(_ context.Context, q, o, by, reason string) (string, error) {
			calls = append(calls, "answer "+q+" "+o)
			return "已回答 " + q, nil
		},
		Asks: func(context.Context) (string, error) {
			calls = append(calls, "asks")
			return "Q-x-1  R-x-1", nil
		},
		ResumeAll: func(context.Context) (string, error) {
			calls = append(calls, "resume-all")
			return "已解除全局熔断", nil
		},
	}
	clitest.ServeSource(t, home, src)

	for _, tt := range []struct {
		args []string
		out  string
	}{
		{[]string{"resume", "R-x-1"}, "已继续 R-x-1\n"},
		{[]string{"continue", "--reason", "keep ci.yml", "R-x-1"}, "已继续 R-x-1\n"}, // D-441
		{[]string{"cancel", "R-x-2"}, "已取消 R-x-2\n"},
		{[]string{"answer", "Q-x-1", "raise"}, "已回答 Q-x-1\n"},
		{[]string{"asks"}, "Q-x-1  R-x-1\n"},
		{[]string{"resume-all"}, "已解除全局熔断\n"},
	} {
		out.Reset()
		errb.Reset()
		if code := run(tt.args, &out, &errb); code != 0 || out.String() != tt.out {
			t.Errorf("%v: code %d, stdout %q, stderr %q", tt.args, code, out.String(), errb.String())
		}
	}
	if got := strings.Join(calls, ","); got != "resume R-x-1|,resume R-x-1|keep ci.yml,cancel R-x-2,answer Q-x-1 raise,asks,resume-all" {
		t.Errorf("daemon saw %q", got)
	}
	for _, args := range [][]string{{"resume"}, {"continue", "R-x-1", "--reason"}, {"cancel", "a", "b"}, {"resume-all", "x"}, {"answer", "Q-x-1"}, {"asks", "x"}} {
		if code := run(args, &out, &errb); code != 2 {
			t.Errorf("%v: code %d, want a usage error", args, code)
		}
	}
}
