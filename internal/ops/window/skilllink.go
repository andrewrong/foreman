package window

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// skillName is the skill every requirement window loads before filing a draft.
const skillName = "foreman-submit"

// linkSkill makes the foreman-submit skill of the DEPLOYED foreman visible to a
// requirement window (D-522): <cwd>/.claude/skills/foreman-submit becomes a link
// to <home>/services/foreman/current/skills/foreman-submit. The target names
// the current link, never a release or the repo, so the skill the window reads
// is the one matching the running foreman's draft validator and moves with a
// deploy or a rollback. The link is kept out of the project's git through
// .git/info/exclude (no tracked file changes). It runs at every window start:
// a wrong or stale link is repointed, a right one is left alone. It never
// replaces something that is not a link (the project's own skill), and does
// nothing before a release carries the skill. Trouble is reported, not fatal.
func linkSkill(e Env, w Window) {
	if err := ensureSkillLink(e.Home, w.Cwd); err != nil {
		fmt.Fprintf(e.Stderr, "foreman window: %s 技能链接未建立：%v\n", skillName, err)
	}
}

func ensureSkillLink(home, cwd string) error {
	target := filepath.Join(home, "services", "foreman", "current", "skills", skillName)
	if _, err := os.Stat(target); err != nil {
		return nil // no release carries the skill yet
	}
	link := filepath.Join(cwd, ".claude", "skills", skillName)
	switch cur, err := os.Readlink(link); {
	case err == nil && cur == target:
	case err == nil:
		if err := os.Remove(link); err != nil {
			return err
		}
		if err := os.Symlink(target, link); err != nil {
			return err
		}
	case errors.Is(err, fs.ErrNotExist):
		if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
			return err
		}
		if err := os.Symlink(target, link); err != nil {
			return err
		}
	default:
		return nil // a real directory or file: the project's own, left alone
	}
	return excludeFromGit(cwd, "/.claude/skills/"+skillName)
}

// excludeFromGit adds line to the repository's .git/info/exclude when cwd is a
// git checkout and the line is not there yet.
func excludeFromGit(cwd, line string) error {
	file := excludeFile(cwd)
	if file == "" {
		return nil
	}
	b, err := os.ReadFile(file)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	for _, l := range strings.Split(string(b), "\n") {
		if strings.TrimSpace(l) == line {
			return nil
		}
	}
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		return err
	}
	if len(b) > 0 && b[len(b)-1] != '\n' {
		line = "\n" + line
	}
	f, err := os.OpenFile(file, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	if _, err := f.WriteString(line + "\n"); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// excludeFile is info/exclude of the git directory of cwd: .git itself, or for
// a worktree the common directory its .git file points to; "" outside git.
func excludeFile(cwd string) string {
	dot := filepath.Join(cwd, ".git")
	fi, err := os.Stat(dot)
	switch {
	case err != nil:
		return ""
	case fi.IsDir():
		return filepath.Join(dot, "info", "exclude")
	}
	b, err := os.ReadFile(dot)
	gitdir, ok := strings.CutPrefix(strings.TrimSpace(string(b)), "gitdir:")
	if err != nil || !ok {
		return ""
	}
	gitdir = strings.TrimSpace(gitdir)
	if !filepath.IsAbs(gitdir) {
		gitdir = filepath.Join(cwd, gitdir)
	}
	if c, err := os.ReadFile(filepath.Join(gitdir, "commondir")); err == nil {
		common := strings.TrimSpace(string(c))
		if !filepath.IsAbs(common) {
			common = filepath.Join(gitdir, common)
		}
		gitdir = common
	}
	return filepath.Join(gitdir, "info", "exclude")
}
