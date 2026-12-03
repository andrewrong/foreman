package integrate

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/andrewrong/foreman/internal/spec/model"
)

// linePrefix is the text before the first ": " of a body line (D-137).
func linePrefix(l string) string {
	p, _, _ := strings.Cut(l, ": ")
	return strings.TrimSpace(p)
}

// ApplyDerived puts the lines derived from the diff (pr.body_derive, D-258) in
// charge of their prefixes: commit lines with the prefix of a derived line are
// removed, then the derived lines are appended. dropped are the removed commit
// lines whose text differed from what was derived. Blank derived lines are
// skipped.
func ApplyDerived(commit, derived []string) (kept, dropped []string) {
	var d []string
	want := map[string]string{} // prefix -> last derived line
	for _, l := range derived {
		if l = strings.TrimSpace(l); l != "" {
			d = append(d, l)
			want[linePrefix(l)] = l
		}
	}
	for _, l := range commit {
		l = strings.TrimSpace(l)
		repl, ok := want[linePrefix(l)]
		switch {
		case !ok:
			kept = append(kept, l)
		case l != repl:
			dropped = append(dropped, l)
		}
	}
	return append(kept, d...), dropped
}

// DeriveCache remembers the last pr.body_derive output: the lines depend on the
// head and the command only, so a poll that finds both unchanged does not run
// the command (and its sandbox checkout) again.
type DeriveCache struct {
	mu    sync.Mutex
	key   string
	lines []string
}

func (c *DeriveCache) get(key string) ([]string, bool) {
	if c == nil {
		return nil, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.lines, c.key == key && key != ""
}

func (c *DeriveCache) put(key string, lines []string) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.key, c.lines = key, lines
}

// derivedLines runs pr.body_derive on head's checkout (D-258) with the body
// composed so far on stdin and returns the lines it printed. None configured:
// nil. A failure is held for the owner like pr.body_check (D-165): the body is
// a function of the requirement and its commits, so a retry gives the same
// result, and the coder's unchecked line must not go out instead.
func derivedLines(ctx context.Context, env Env, r Request, head, body string) ([]string, error) {
	if len(r.BodyDerive) == 0 {
		return nil, nil
	}
	key := head + "\x00" + strings.Join(r.BodyDerive, "\x00")
	if lines, ok := env.Derived.get(key); ok {
		return lines, nil
	}
	if env.BodyCheck == nil {
		return nil, model.NeedsAction("项目配置了 pr.body_derive，但 foremand 没有接好运行它的环境；请联系开发会话", errors.New("integrate: pr.body_derive without a runner"))
	}
	res, err := env.BodyCheck(ctx, r.BodyDerive, head, body)
	if err != nil {
		return nil, model.NeedsAction("pr.body_derive 命令无法运行（"+r.BodyDerive[0]+"），这是环境或配置问题；"+
			"请检查命令是否存在、能否在沙箱里运行，改好后用 foreman resume 继续", fmt.Errorf("integrate: pr.body_derive: %w", err))
	}
	if !res.Passed {
		return nil, model.NeedsAction(fmt.Sprintf("项目的 pr.body_derive 命令失败（%s，退出码 %d）；PR 尚未创建或更新，coder 写的 PR-Body 行不会代替它发出。"+
			"请修好命令（配置热加载，无需重启）后用 foreman resume 继续。\n输出：\n%s", strings.Join(r.BodyDerive, " "), res.Code, res.Output),
			fmt.Errorf("integrate: pr.body_derive exit %d", res.Code))
	}
	var lines []string
	for _, l := range strings.Split(res.Stdout, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			lines = append(lines, l)
		}
	}
	env.Derived.put(key, lines)
	return lines, nil
}

// composedBody is the PR body: ComposeBody over the commits' PR-Body lines,
// where the lines pr.body_derive derived from the diff replace the coder's
// lines of the same prefix (D-258). What was dropped is logged.
func composedBody(ctx context.Context, env Env, r Request, head string) (string, error) {
	lines, err := env.Integ.PRBodyLines(ctx, r.ReqID)
	if err != nil {
		return "", fmt.Errorf("integrate: PR-Body trailers: %w", err)
	}
	derived, err := derivedLines(ctx, env, r, head, ComposeBody(r.Body, r.BodyAppend, lines))
	if err != nil {
		return "", err
	}
	if len(derived) > 0 {
		var dropped []string
		lines, dropped = ApplyDerived(lines, derived)
		if env.Log != nil && len(dropped) > 0 {
			env.Log.Info("pr body: coder lines replaced by lines derived from the diff", "req", r.ReqID, "dropped", dropped, "derived", derived)
		}
	}
	return ComposeBody(r.Body, r.BodyAppend, lines), nil
}
