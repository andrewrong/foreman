package failure

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/ops/window"
	"github.com/andrewrong/foreman/internal/pipeline/state"
	stagecheck "github.com/andrewrong/foreman/internal/stage/check"
	"github.com/andrewrong/foreman/internal/store/sqlite"
)

const (
	brokenShown        = 10  // tests one note names
	brokenCommandRunes = 120 // of a command that stands for unnamed tests
)

// BrokenBase tells a project's requirement window that tests fail on its base
// branch (D-682), so somebody files the fix; foreman files nothing itself. The
// tests already told are kept in global.db until the base passes again, so a
// test is told once. A project with no requirement window gets the note in the
// main window's notes, as window notes do (D-414).
type BrokenBase struct {
	Global  *sqlite.DB
	Clock   clock.Clock
	Home    string
	Project string
	Main    func(ctx context.Context, text string) error
	Logf    func(string, ...any)

	mu sync.Mutex // check runs report in parallel
}

type brokenState struct {
	Since string   `json:"since"`
	Tests []string `json:"tests"`
}

func (b *BrokenBase) key() string { return "basebroken/" + b.Project }

// Failed leaves a note when fails, seen on commit base, name a test not told
// yet. A note that could not be left is tried again at the next report.
func (b *BrokenBase) Failed(ctx context.Context, base string, fails []stagecheck.PkgFailure) {
	if b == nil {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if err := b.failed(ctx, base, fails); err != nil {
		LogfOr(b.Logf)("broken base note for %s: %v", b.Project, err)
	}
}

func (b *BrokenBase) failed(ctx context.Context, base string, fails []stagecheck.PkgFailure) error {
	var st brokenState
	var raw string
	switch err := b.Global.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT value FROM meta WHERE key = ?`, b.key()).Scan(&raw)
	}); {
	case err == sql.ErrNoRows:
	case err != nil:
		return err
	default:
		_ = json.Unmarshal([]byte(raw), &st) // unreadable: as if nothing was told
	}
	var fresh, known []string
	for _, f := range fails {
		names := []string{f.Pkg} // no test names: the item is the command
		if len(f.Tests) > 0 {
			names = names[:0]
			for _, t := range f.Tests {
				names = append(names, f.Pkg+": "+t)
			}
		}
		for _, name := range names {
			if slices.Contains(st.Tests, name) {
				known = append(known, name)
			} else {
				fresh = append(fresh, name)
			}
		}
	}
	if len(fresh) == 0 {
		return nil
	}
	if st.Since == "" {
		st.Since = b.Clock.Now().UTC().Format("2006-01-02 15:04 UTC")
	}
	names := append(slices.Clone(fresh), known...)
	list := "- " + strings.Join(names[:min(len(names), brokenShown)], "\n- ")
	if n := len(names) - brokenShown; n > 0 {
		list += fmt.Sprintf("\n- 另有 %d 个", n)
	}
	text := fmt.Sprintf("项目 %s 主干上有测试失败（基线提交 %s，自 %s 起）：\n%s\n这些测试在主干上就是坏的，foreman 暂时放行；请判断是修代码还是改测试，提一个修复需求",
		b.Project, short7(base), st.Since, list)
	ids, err := window.LeaveForProject(window.Env{Home: b.Home, Environ: []string{"FOREMAN_CALLER=foreman"}}, b.Project, text)
	if err == nil && len(ids) == 0 {
		err = b.Main(ctx, "项目 "+b.Project+" 没有需求窗口，请代为处理或转交：\n"+text)
	}
	if err != nil {
		return err
	}
	st.Tests = append(st.Tests, fresh...)
	out, err := json.Marshal(st)
	if err != nil {
		return err
	}
	return b.Global.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO meta (key, value) VALUES (?, ?) ON CONFLICT (key) DO UPDATE SET value = excluded.value`, b.key(), string(out))
		return err
	})
}

// commandItem stands for a failure that names no test (vitest, tsc, a linter):
// the configured command, redacted and shortened, never anything it printed.
func commandItem(command []string) []stagecheck.PkgFailure {
	if len(command) > 0 && filepath.IsAbs(command[0]) {
		command = append([]string{filepath.Base(command[0])}, command[1:]...)
	}
	line := strings.Join(strings.Fields(state.Redact(strings.Join(command, " "))), " ")
	if r := []rune(line); len(r) > brokenCommandRunes {
		line = string(r[:brokenCommandRunes]) + "…"
	}
	if line == "" {
		line = "（无法识别）"
	}
	return []stagecheck.PkgFailure{{Pkg: "命令 " + line}}
}

// Passed forgets what was told: the base passes again. A note already left
// stays, the mailbox cannot withdraw one.
func (b *BrokenBase) Passed(ctx context.Context) {
	if b == nil {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if err := b.Global.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `DELETE FROM meta WHERE key = ?`, b.key())
		return err
	}); err != nil {
		LogfOr(b.Logf)("broken base note for %s: %v", b.Project, err)
	}
}
