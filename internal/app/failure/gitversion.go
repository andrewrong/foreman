package failure

import (
	"context"
	"fmt"
	"os/exec"
	"path/filepath"
	"slices"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/notify/note"
	"github.com/andrewrong/foreman/internal/pipeline/recover"
	"github.com/andrewrong/foreman/internal/store/sqlite"
	wsgit "github.com/andrewrong/foreman/internal/workspace/git"
)

// GitVersions is the startup check of the gits foreman depends on (D-701: its
// diffs use --attr-source). work is work.db, where main_notes lives.
type GitVersions struct {
	Work  *sqlite.DB
	Clock clock.Clock
	Logf  func(format string, args ...any)
}

// Check looks at the daemon's git binary and at the first git on the sandbox
// PATH (none checked when the PATH is empty). A failed check is also a note for
// the owner, once while it stays open; it stops nothing by itself.
func (g GitVersions) Check(ctx context.Context, daemonBin, sandboxPath string) []recover.Check {
	out := []recover.Check{g.check(ctx, "git-version", daemonBin, "评审和门禁的 diff 会全部失败")}
	for _, dir := range filepath.SplitList(sandboxPath) {
		if bin, err := exec.LookPath(filepath.Join(dir, "git")); err == nil {
			return append(out, g.check(ctx, "git-version-sandbox", bin, "会话里用到 --attr-source 的命令会失败"))
		}
	}
	return out
}

func (g GitVersions) check(ctx context.Context, name, bin, effect string) recover.Check {
	version, ok, err := wsgit.Version(ctx, bin)
	c := recover.Check{Name: name, OK: ok, Detail: bin + " " + version}
	need := "需要 >= " + wsgit.MinVersion + "（diff 用到 --attr-source）"
	switch {
	case err != nil:
		c.Detail = fmt.Sprintf("读不出 git 版本（%s），%s：%v", need, effect, err)
	case !ok:
		c.Detail = fmt.Sprintf("git 版本太旧：%s 是 %s，%s，%s；请升级 git 后重启 foremand", bin, version, need, effect)
	}
	if c.OK {
		return c
	}
	noteOnce(ctx, g.Work, g.Clock, g.Logf, c)
	return c
}

// noteOnce leaves the failed startup check c as a note, once while it stays open.
func noteOnce(ctx context.Context, work *sqlite.DB, clk clock.Clock, logf func(string, ...any), c recover.Check) {
	notes := note.Store{DB: work, Clock: clk}
	open, err := notes.Open(ctx)
	if err == nil && !slices.ContainsFunc(open, func(n note.Note) bool { return n.Text == c.Detail }) {
		_, err = notes.Add(ctx, preflightFrom, c.Detail)
	}
	if err != nil {
		LogfOr(logf)("%s: note: %v", c.Name, err)
	}
}
