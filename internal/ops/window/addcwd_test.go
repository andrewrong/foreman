package window

import (
	"os"
	"path/filepath"
	"testing"
)

// projectRepo makes a repo directory beside the rig's cwd and a project config
// for name pointing at it.
func (r *rig) projectRepo(name string) string {
	r.t.Helper()
	repo := filepath.Join(filepath.Dir(r.cwd), "repo-"+name)
	if err := os.MkdirAll(repo, 0o700); err != nil {
		r.t.Fatal(err)
	}
	r.write(filepath.Join(r.home, "config", "projects", name+".toml"),
		"repo_path = \""+repo+"\"\ngithub_repo = \"someone/"+name+"\"\ndefault_branch = \"main\"\nl0 = [[\"true\"]]\n")
	return repo
}

func (r *rig) windowCwd(id string) string {
	r.t.Helper()
	w, err := load(r.home, id)
	if err != nil {
		r.t.Fatal(err)
	}
	return w.Cwd
}

// test:window-add-cwd-from-project-config (D-482)
func TestWindowAddCwdFromProjectConfig(t *testing.T) {
	r := newRig(t)
	demo, alpha := r.projectRepo("demo"), r.projectRepo("alpha")
	r.ok("add", "demo")
	if got := r.windowCwd("demo"); got != demo {
		t.Errorf("project defaulting to the id: cwd = %q, want %q", got, demo)
	}
	r.ok("add", "p0-req", "--project", "alpha")
	if got := r.windowCwd("p0-req"); got != alpha {
		t.Errorf("--project alpha: cwd = %q, want %q", got, alpha)
	}
}

// test:window-add-cwd-flag-wins (D-482)
func TestWindowAddCwdFlagWins(t *testing.T) {
	r := newRig(t)
	r.projectRepo("demo")
	explicit := filepath.Join(filepath.Dir(r.cwd), "elsewhere")
	if err := os.MkdirAll(explicit, 0o700); err != nil {
		t.Fatal(err)
	}
	r.ok("add", "demo", "--cwd", explicit)
	if got := r.windowCwd("demo"); got != explicit {
		t.Errorf("cwd = %q, want %q", got, explicit)
	}
	if r.run("add", "p0-home", "--cwd", r.user) == 0 {
		t.Error("a --cwd that is the user home was accepted")
	}
}

// test:window-add-cwd-needs-config-or-flag (D-482)
func TestWindowAddCwdNeedsConfigOrFlag(t *testing.T) {
	r := newRig(t)
	if code := r.run("add", "newproj"); code != 1 {
		t.Fatalf("exit %d, want 1", code)
	}
	const want = "foreman window: 项目 newproj 没有配置（config/projects/newproj.toml），不知道代码目录：请用 --cwd 指定，或先创建项目配置\n"
	if got := r.errOut.String(); got != want {
		t.Errorf("stderr = %q, want %q", got, want)
	}
	if _, err := os.Stat(r.win("newproj", "window.toml")); !os.IsNotExist(err) {
		t.Errorf("a window was created without a directory: %v", err)
	}
}

// test:window-add-dev-cwd-is-current-dir (D-482)
func TestWindowAddDevCwdIsCurrentDir(t *testing.T) {
	r := newRig(t)
	r.ok("add", "main")
	if got := r.windowCwd("main"); got != r.cwd {
		t.Errorf("dev window cwd = %q, want the current dir %q", got, r.cwd)
	}
}
