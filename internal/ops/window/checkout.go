package window

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/gofrs/flock"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/config/schema"
	"github.com/andrewrong/foreman/internal/ops"
)

// D-565: the owner's project checkouts (the window cwds) follow origin. A
// checkout is moved forward only when it is clean, on the default branch and
// the move is a fast-forward; otherwise nothing is touched and one reason is
// recorded for `foreman status`. Never reset, stash or switch branch.

const checkoutsFile = "checkouts.json"

// checkoutRecord is why one directory was not brought up to date. Behind < 0
// means the distance is unknown (not a repository, fetch failed).
type checkoutRecord struct {
	Project string `json:"project"`
	Behind  int    `json:"behind"`
	Reason  string `json:"reason"`
}

// SyncCheckouts updates the checkout of every window that has a project and
// rewrites the records status shows. A directory is looked at once however many
// windows share it.
func SyncCheckouts(ctx context.Context, e Env) error {
	ws, err := windows(e.Home)
	if err != nil {
		return err
	}
	recs := map[string]checkoutRecord{}
	seenDirs := map[string]bool{}
	for _, w := range ws {
		if w.Project == "" || seenDirs[w.Cwd] {
			continue
		}
		seenDirs[w.Cwd] = true
		if rec := syncCheckout(ctx, e, w); rec != nil {
			recs[w.Cwd] = *rec
		}
	}
	// Records of the directories looked at are replaced; one a window start
	// wrote meanwhile is kept, one for a directory that is no longer a window
	// (judged by the registry as it is under the lock) is dropped.
	return updateCheckouts(e.Home, func(cur map[string]checkoutRecord) {
		now, _ := windows(e.Home)
		for d := range cur {
			if !seenDirs[d] && !slices.ContainsFunc(now, func(w Window) bool { return w.Project != "" && w.Cwd == d }) {
				delete(cur, d)
			}
		}
		for d := range seenDirs {
			if rec, ok := recs[d]; ok {
				cur[d] = rec
			} else {
				delete(cur, d)
			}
		}
	})
}

// syncWindowCheckout is the window-start check: only this window's directory,
// merged into the stored records. It never fails the launch.
func syncWindowCheckout(ctx context.Context, e Env, w Window) {
	if w.Project == "" {
		return
	}
	rec := syncCheckout(ctx, e, w)
	_ = updateCheckouts(e.Home, func(recs map[string]checkoutRecord) { // a lost record only hides one status line
		if rec != nil {
			recs[w.Cwd] = *rec
		} else {
			delete(recs, w.Cwd)
		}
	})
}

// githubRepo is the configured GitHub repository (owner/name) of project, ""
// when the configuration does not say: no credential goes anywhere then.
func githubRepo(home, project string) string {
	cfg, err := schema.Load(home)
	if err != nil {
		return ""
	}
	return cfg.Projects[project].GitHubRepo
}

// syncCheckout returns nil when the directory is current (or was just fast-
// forwarded) and the reason it was left alone otherwise.
func syncCheckout(ctx context.Context, e Env, w Window) *checkoutRecord {
	skip := func(behind int, format string, a ...any) *checkoutRecord {
		return &checkoutRecord{Project: w.Project, Behind: behind, Reason: fmt.Sprintf(format, a...)}
	}
	git := func(args ...string) (string, error) {
		out, err := ops.Git(ctx, w.Cwd, nil, args...)
		return strings.TrimSpace(out), err
	}
	if out, err := git("rev-parse", "--is-inside-work-tree"); err != nil || out != "true" {
		return skip(-1, "不是 git 仓库")
	}
	branch := defaultBranch(git)
	var done bool
	var err error
	if e.Fetch != nil {
		done, err = e.Fetch(ctx, githubRepo(e.Home, w.Project), w.Cwd, branch)
	}
	if !done && err == nil {
		_, err = git("fetch", "--quiet", "origin", branch)
	}
	if err != nil {
		return skip(-1, "%s", firstLine(err.Error()))
	}
	remote := "origin/" + branch
	behind, err := count(git, "HEAD.."+remote)
	if err != nil {
		return skip(-1, "%s", firstLine(err.Error()))
	}
	if behind == 0 {
		return nil
	}
	cur, err := git("symbolic-ref", "--short", "-q", "HEAD")
	if err != nil || cur == "" {
		return skip(behind, "当前不在分支上（detached HEAD），默认分支是 %s", branch)
	}
	if cur != branch {
		return skip(behind, "当前在分支 %s，不是默认分支 %s", cur, branch)
	}
	if out, err := git("status", "--porcelain", "--untracked-files=no"); err != nil {
		return skip(behind, "%s", firstLine(err.Error()))
	} else if out != "" {
		return skip(behind, "有未提交的改动")
	}
	ahead, err := count(git, remote+"..HEAD")
	if err != nil {
		return skip(behind, "%s", firstLine(err.Error()))
	}
	if ahead > 0 {
		return skip(behind, "本地有 %d 个提交不在 %s 上，无法快进", ahead, remote)
	}
	if _, err := git("merge", "--ff-only", "--quiet", remote); err != nil {
		if strings.Contains(err.Error(), "untracked") {
			return skip(behind, "有未跟踪文件会被覆盖，无法快进")
		}
		return skip(behind, "%s", firstLine(err.Error()))
	}
	return nil
}

// defaultBranch is what origin/HEAD points at, else main or master.
func defaultBranch(git func(args ...string) (string, error)) string {
	if out, err := git("symbolic-ref", "--short", "-q", "refs/remotes/origin/HEAD"); err == nil {
		if b, ok := strings.CutPrefix(out, "origin/"); ok && b != "" {
			return b
		}
	}
	if _, err := git("rev-parse", "--verify", "--quiet", "refs/remotes/origin/master"); err == nil {
		if _, err := git("rev-parse", "--verify", "--quiet", "refs/remotes/origin/main"); err != nil {
			return "master"
		}
	}
	return "main"
}

func count(git func(args ...string) (string, error), rng string) (int, error) {
	out, err := git("rev-list", "--count", rng)
	if err != nil {
		return 0, err
	}
	return strconv.Atoi(out)
}

func firstLine(s string) string {
	s, _, _ = strings.Cut(strings.TrimSpace(s), "\n")
	if r := []rune(s); len(r) > 200 {
		s = string(r[:200])
	}
	return s
}

func loadCheckouts(home string) map[string]checkoutRecord {
	recs := map[string]checkoutRecord{}
	if b, err := os.ReadFile(filepath.Join(home, windowsDir, checkoutsFile)); err == nil {
		_ = json.Unmarshal(b, &recs) // a damaged record is rebuilt by the next check
	}
	return recs
}

// updateCheckouts is the one read-modify-write of checkouts.json: windows
// opening and the daemon round run in different processes, so the file is
// changed under an exclusive flock (D-571). The slow git work stays outside.
func updateCheckouts(home string, mutate func(map[string]checkoutRecord)) error {
	dir := filepath.Join(home, windowsDir)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	lk := flock.New(filepath.Join(dir, checkoutsFile+".lock"))
	if err := lk.Lock(); err != nil {
		return err
	}
	defer lk.Unlock()
	recs := loadCheckouts(home)
	mutate(recs)
	return saveCheckouts(home, recs)
}

func saveCheckouts(home string, recs map[string]checkoutRecord) error {
	dir := filepath.Join(home, windowsDir)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	b, err := json.Marshal(recs)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, checkoutsFile+".*")
	if err != nil {
		return err
	}
	_, werr := tmp.Write(b)
	if err := errors.Join(werr, tmp.Close()); err != nil {
		os.Remove(tmp.Name())
		return err
	}
	if err := os.Rename(tmp.Name(), filepath.Join(dir, checkoutsFile)); err != nil {
		os.Remove(tmp.Name())
		return err
	}
	return nil
}

// CheckoutLines are the status lines (Chinese, for the owner) of the
// directories that were left behind, in directory order.
func CheckoutLines(home string) []string {
	recs := loadCheckouts(home)
	dirs := make([]string, 0, len(recs))
	for d := range recs {
		dirs = append(dirs, d)
	}
	slices.Sort(dirs)
	var lines []string
	for _, d := range dirs {
		r := recs[d]
		if r.Behind < 0 {
			lines = append(lines, fmt.Sprintf("%s（%s）：项目目录未更新：%s", r.Project, d, r.Reason))
			continue
		}
		lines = append(lines, fmt.Sprintf("%s（%s）：项目目录落后 %d 个提交、未更新：%s", r.Project, d, r.Behind, r.Reason))
	}
	return lines
}

// checkoutTimeout bounds the window-start check: a slow network must not keep
// the owner from opening the window.
const checkoutTimeout = 60 * time.Second

func syncOnOpen(e Env, w Window) {
	ctx, cancel := clock.WithTimeout(context.Background(), e.clk(), checkoutTimeout)
	defer cancel()
	syncWindowCheckout(ctx, e, w)
}

// CheckoutEvery is how often the daemon looks at the project directories when
// no requirement merged.
const CheckoutEvery = 30 * time.Minute

// CheckoutPass remembers the last daemon round. Only the daemon loop uses it.
type CheckoutPass struct {
	ran    bool
	merged int
	at     time.Time
}

// Tick syncs the checkouts when this is the first round, the number of merged
// pull requests changed, or CheckoutEvery has passed. A failure is only logged.
func (p *CheckoutPass) Tick(ctx context.Context, e Env, merged int, now time.Time, logf func(string, ...any)) {
	if p.ran && merged == p.merged && now.Sub(p.at) < CheckoutEvery {
		return
	}
	*p = CheckoutPass{ran: true, merged: merged, at: now}
	if err := SyncCheckouts(ctx, e); err != nil && logf != nil {
		logf("project checkouts: %v", err)
	}
}
