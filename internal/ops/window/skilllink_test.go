package window

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// deploySkill puts a foreman-submit skill into a release and points current at it.
func (r *rig) deploySkill(body string) string {
	r.t.Helper()
	svc := filepath.Join(r.home, "services", "foreman")
	r.write(filepath.Join(svc, "releases", "abc", "skills", "foreman-submit", "SKILL.md"), body)
	cur := filepath.Join(svc, "current")
	os.Remove(cur)
	if err := os.Symlink(filepath.Join("releases", "abc"), cur); err != nil {
		r.t.Fatal(err)
	}
	return filepath.Join(cur, "skills", "foreman-submit")
}

// test:window-skill-link (D-522): a requirement window sees the foreman-submit
// skill of the DEPLOYED foreman through a link in the project's .claude/skills
// that names the current path (not a release, not the repo). The launcher fixes
// a stale link at every start, leaves a right one alone and keeps the link out
// of the project's git without touching a tracked file.
func TestWindowSkillLink(t *testing.T) {
	r := newRig(t)
	want := r.deploySkill("deployed skill\n")
	excludeFile := filepath.Join(r.cwd, ".git", "info", "exclude")
	r.write(excludeFile, "# existing\n")
	link := filepath.Join(r.cwd, ".claude", "skills", "foreman-submit")

	r.ok("add", "p0-req")
	r.ok("_exec", "p0-req")
	if got, err := os.Readlink(link); err != nil || got != want {
		t.Fatalf("link = %q, %v; want %q", got, err, want)
	}
	if b, err := os.ReadFile(filepath.Join(link, "SKILL.md")); err != nil || string(b) != "deployed skill\n" {
		t.Fatalf("skill read through the link: %q %v", b, err)
	}
	excl := r.read(excludeFile)
	if !strings.Contains(excl, "# existing\n") || strings.Count(excl, "/.claude/skills/foreman-submit") != 1 {
		t.Fatalf("exclude file: %q", excl)
	}

	// A stale link (an old repo path) is repointed.
	os.Remove(link)
	if err := os.Symlink(filepath.Join(r.cwd, "old-tree"), link); err != nil {
		t.Fatal(err)
	}
	r.ok("_exec", "p0-req")
	if got, _ := os.Readlink(link); got != want {
		t.Fatalf("stale link not repointed: %q", got)
	}
	// A right link stays and the exclude line is not repeated.
	r.ok("_exec", "p0-req")
	if got, _ := os.Readlink(link); got != want {
		t.Fatalf("right link changed: %q", got)
	}
	if n := strings.Count(r.read(excludeFile), "foreman-submit"); n != 1 {
		t.Fatalf("exclude line repeated %d times", n)
	}
}

// test:window-skill-link-careful (D-522): nothing is linked before a release
// carries the skill, a project's own skill directory is never replaced, and a
// development window gets no link.
func TestWindowSkillLinkCareful(t *testing.T) {
	r := newRig(t)
	link := filepath.Join(r.cwd, ".claude", "skills", "foreman-submit")
	r.ok("add", "p0-req")
	r.ok("_exec", "p0-req") // no deployed skill yet: the window still starts
	if _, err := os.Lstat(link); err == nil {
		t.Fatal("link made without a deployed skill")
	}

	r.deploySkill("deployed skill\n")
	r.write(filepath.Join(link, "SKILL.md"), "the project's own\n")
	r.ok("_exec", "p0-req")
	if fi, err := os.Lstat(link); err != nil || fi.Mode()&os.ModeSymlink != 0 || r.read(filepath.Join(link, "SKILL.md")) != "the project's own\n" {
		t.Fatalf("project's own skill directory was replaced: %v", err)
	}

	os.RemoveAll(filepath.Join(r.cwd, ".claude"))
	r.ok("add", "main")
	r.ok("_exec", "main")
	if _, err := os.Lstat(link); err == nil {
		t.Fatal("development window got a skill link")
	}
}

// test:window-role-files-requirement (D-522): the generic role text tells a
// requirement window to load the foreman-submit skill before any draft.
func TestWindowRoleFilesRequirement(t *testing.T) {
	r := newRig(t)
	r.ok("add", "p0-req")
	r.ok("_exec", "p0-req")
	p := r.flag("--append-system-prompt")
	i := strings.Index(p, "## Filing a requirement")
	if i < 0 {
		t.Fatalf("no filing section:\n%s", p)
	}
	sec := p[i:]
	if j := strings.Index(sec[3:], "\n## "); j >= 0 {
		sec = sec[:j+3]
	}
	for _, want := range []string{"/foreman-submit", "before", "real sample", "assumption"} {
		if !strings.Contains(sec, want) {
			t.Errorf("filing section lacks %q:\n%s", want, sec)
		}
	}
	if strings.Contains(sec, "enough to file a requirement") {
		t.Errorf("filing section still says two commands are enough:\n%s", sec)
	}
}
