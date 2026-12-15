package check

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/sandbox/launch"
	"github.com/andrewrong/foreman/internal/spec/model"
	"github.com/andrewrong/foreman/internal/testkit"
	"github.com/andrewrong/foreman/internal/workspace/session"
)

// An L0 command can read git history in the checkout under the real srt
// policy: the objects of the base commit (in the mirror) and of the head (made
// in the integration directory) are both reachable, though the sandbox may read
// only the mirror's objects (access.yaml R0). It skips without srt, like the
// other real-sandbox tests (FOREMAN_TEST_SRT, FOREMAN_TEST_NODE_DIR).
func TestL0GitReadsHistoryUnderRealSandbox(t *testing.T) {
	srt, node := os.Getenv("FOREMAN_TEST_SRT"), os.Getenv("FOREMAN_TEST_NODE_DIR")
	if srt == "" || node == "" {
		t.Skip("FOREMAN_TEST_SRT and FOREMAN_TEST_NODE_DIR must be set")
	}
	w := newWorldSeeded(t, nil, map[string]string{"seed.txt": "seed\n"})
	ctx := context.Background()
	lr, err := launch.Launcher{SrtPath: srt, NodeDir: node}.Resolve()
	if err != nil {
		t.Fatal(err)
	}
	w.env.Launcher = lr
	owner := filepath.Join(w.root, "owner")
	testkit.Mkdir(t, owner)
	w.env.Policy.OwnerHome = owner
	w.env.Policy.MirrorRepo = session.MirrorDir(w.git.Home(), "p")
	base, err := w.git.Line(ctx, w.sess.Dir, "rev-parse", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	w.commit(map[string]string{"sum.go": sumGo("a + b")})
	req := w.req()
	req.Commands = [][]string{
		{"git", "ls-tree", "-r", "--name-only", "-z", BasePlaceholder},
		{"git", "merge-base", "HEAD", "origin/main"},
		{"git", "log", "--format=%H", "-n", "2"},
	}
	ev, err := Run(ctx, w.env, req)
	if err != nil || ev.Name != model.EventCheckPass {
		t.Fatalf("event %+v err %v", ev, err)
	}
	log, err := os.ReadFile(filepath.Join(req.RunDir, L0LogFile))
	if err != nil {
		t.Fatal(err)
	}
	// A commit sha is no secret (D-287), so the log shows it as is: the base
	// tree lists the seed's files, and merge-base and log print the base commit.
	if !strings.Contains(string(log), "seed.txt") || strings.Count(string(log), base) < 2 {
		t.Errorf("log lacks the base tree or commits (base %s):\n%s", base, log)
	}
}
