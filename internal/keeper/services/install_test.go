package services

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const installGood = `
[services.tailnet-serve]
way = "install"
repo = "acme/tailnet-serve"
artifacts = ["tailnet-serve.py", "README"]
install_dir = "/opt/tools/bin"
deploy = "auto"
`

// test:install-way-rejects-run-and-health (D-458): way=install needs repo,
// artifacts and an absolute install_dir (build is optional); every key that
// describes a supervised process is refused, and the declaration is read as is.
func TestInstallWayRejectsRunAndHealth(t *testing.T) {
	t.Parallel()
	all, err := Parse("/h", installGood)
	if err != nil {
		t.Fatal(err)
	}
	s := all["tailnet-serve"]
	if !s.IsInstall() || s.External() || s.Dir != "/h/services/tailnet-serve" || s.InstallDir != "/opt/tools/bin" || len(s.Build) != 0 {
		t.Fatalf("declaration: %+v", s)
	}
	for name, tc := range map[string]struct{ line, want string }{
		"run":           {`run = ["./x"]`, "run"},
		"health":        {`health = "http://127.0.0.1:1/h"`, "health"},
		"lifecycle":     {`lifecycle = "http://127.0.0.1:1/l"`, "lifecycle"},
		"boot":          {"boot = true", "boot"},
		"env":           {"env = { A = \"b\" }", "env"},
		"settle_ok":     {"settle_ok = 2", "settle"},
		"settle_wait":   {`settle_wait = "1m"`, "settle"},
		"restart":       {`restart_unhealthy = "1m"`, "restart_unhealthy"},
		"stop_grace":    {`stop_grace = "5s"`, "stop_grace"},
		"busy_check":    {`busy_check = ["./b"]`, "busy_check"},
		"migrate":       {`migrate = ["./m"]`, "migrate"},
		"exclusive":     {"exclusive = true", "exclusive"},
		"compose":       {`compose = "c.yaml"`, "compose"},
		"relative dir":  {`install_dir = "bin"`, "install_dir"},
		"bad mode":      {`install_modes = { "README" = "rwx" }`, "install_modes"},
		"unknown mode":  {`install_modes = { "other" = "0644" }`, "install_modes"},
		"abs artifact":  {`artifacts = ["/etc/passwd"]`, "artifact"},
		"nested target": {`artifacts = ["a/x", "b/x"]`, "same file"},
	} {
		// a later key of the same name wins in no TOML parser: replace instead of append where it exists
		text := installGood
		if k, _, ok := strings.Cut(tc.line, " = "); ok && strings.Contains(text, "\n"+k+" = ") {
			lines := strings.Split(text, "\n")
			for i, l := range lines {
				if strings.HasPrefix(l, k+" = ") {
					lines[i] = tc.line
				}
			}
			text = strings.Join(lines, "\n")
		} else {
			text += tc.line + "\n"
		}
		if _, err := Parse("/h", text); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want %q", name, err, tc.want)
		}
	}
	for name, drop := range map[string]string{"artifacts": `artifacts = ["tailnet-serve.py", "README"]`, "install_dir": `install_dir = "/opt/tools/bin"`, "repo": `repo = "acme/tailnet-serve"`} {
		if _, err := Parse("/h", strings.Replace(installGood, drop, "", 1)); err == nil || !strings.Contains(err.Error(), name) {
			t.Errorf("without %s: err = %v", name, err)
		}
	}
	// install_dir and install_modes belong to way = "install" only
	if _, err := Parse("/h", strings.Replace(installGood, `"install"`, `"host"`, 1)+"run = [\"./x\"]\nbuild = [\"make\"]\n"); err == nil || !strings.Contains(err.Error(), "install_dir") {
		t.Errorf("host with install_dir: %v", err)
	}
	// the mode of an artifact: the source mode unless install_modes names it
	with := strings.Replace(installGood, `deploy = "auto"`, "install_modes = { \"README\" = \"0600\" }", 1)
	all, err = Parse("/h", with)
	if err != nil {
		t.Fatal(err)
	}
	if got := all["tailnet-serve"].ArtifactMode("README", 0o644); got != 0o600 {
		t.Errorf("named mode = %o", got)
	}
	if got := all["tailnet-serve"].ArtifactMode("tailnet-serve.py", 0o755); got != 0o755 {
		t.Errorf("source mode = %o", got)
	}
}

// test:install-way-stages-before-rename (D-458): InstallFiles stages
// every file next to its target and renames them only when all are staged, so a
// reader holding the old file keeps a whole file and a failure leaves the old
// files and no temp files behind.
func TestInstallWayStagesBeforeRename(t *testing.T) {
	t.Parallel()
	src, dst := t.TempDir(), filepath.Join(t.TempDir(), "bin")
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(os.WriteFile(filepath.Join(src, "tool.py"), []byte("new tool\n"), 0o755))
	must(os.WriteFile(filepath.Join(src, "README"), []byte("new readme\n"), 0o644))
	all, err := Parse("/h", strings.Replace(strings.Replace(installGood, "/opt/tools/bin", dst, 1), `"tailnet-serve.py"`, `"tool.py"`, 1))
	must(err)
	s := all["tailnet-serve"]
	must(os.MkdirAll(dst, 0o755))
	must(os.WriteFile(filepath.Join(dst, "tool.py"), []byte("old tool\n"), 0o755))
	old, err := os.Open(filepath.Join(dst, "tool.py"))
	must(err)
	defer old.Close()

	// a missing artifact fails before anything is replaced
	must(os.Remove(filepath.Join(src, "README")))
	if err := s.InstallFiles(src); err == nil || !strings.Contains(err.Error(), "README") {
		t.Fatalf("missing artifact: %v", err)
	}
	if got, _ := os.ReadFile(filepath.Join(dst, "tool.py")); string(got) != "old tool\n" {
		t.Fatalf("old file replaced by a failed install: %q", got)
	}
	if names := dirNames(t, dst); strings.Join(names, ",") != "tool.py" {
		t.Fatalf("failed install left %v", names)
	}

	must(os.WriteFile(filepath.Join(src, "README"), []byte("new readme\n"), 0o644))
	must(s.InstallFiles(src))
	if got, _ := os.ReadFile(filepath.Join(dst, "tool.py")); string(got) != "new tool\n" {
		t.Fatalf("tool.py = %q", got)
	}
	if kept := make([]byte, 64); true {
		n, _ := old.Read(kept)
		if string(kept[:n]) != "old tool\n" {
			t.Fatalf("a reader of the old file saw %q: the file was rewritten in place, not replaced", kept[:n])
		}
	}
	for name, want := range map[string]os.FileMode{"tool.py": 0o755, "README": 0o644} {
		if fi, err := os.Stat(filepath.Join(dst, name)); err != nil || fi.Mode().Perm() != want {
			t.Errorf("%s: %v %v, want %o", name, fi, err, want)
		}
	}
	if names := dirNames(t, dst); strings.Join(names, ",") != "README,tool.py" {
		t.Fatalf("install_dir = %v", names)
	}
}

func dirNames(t *testing.T, dir string) []string {
	t.Helper()
	ents, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range ents {
		out = append(out, e.Name())
	}
	return out
}

// test:install-verify-config (D-477): verify is an argv declared for an
// install service only; an empty program is refused.
func TestInstallVerifyConfig(t *testing.T) {
	t.Parallel()
	all, err := Parse("/h", installGood+"verify = [\"tailnet-serve.py\", \"--version\"]\n")
	if err != nil || len(all["tailnet-serve"].Verify) != 2 {
		t.Fatalf("declared verify: %v %+v", err, all)
	}
	for name, text := range map[string]string{
		"empty program": installGood + "verify = [\"\"]\n",
		"host service":  "[services.x]\nway = \"host\"\nrepo = \"a/b\"\nbuild = [\"make\"]\nrun = [\"./x\"]\nverify = [\"true\"]\n",
	} {
		if _, err := Parse("/h", text); err == nil || !strings.Contains(err.Error(), "verify") {
			t.Errorf("%s: err %v, want a verify complaint", name, err)
		}
	}
}
