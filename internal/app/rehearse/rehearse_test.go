package rehearse

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/keeper/services"
)

// gitRepo makes a real repository with one commit holding files.
func gitRepo(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, body := range files {
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, args := range [][]string{{"init", "-q", "-b", "main"}, {"add", "-A"}, {"-c", "user.name=t", "-c", "user.email=t@example.invalid", "commit", "-q", "-m", "init"}} {
		c := exec.Command("git", args...)
		c.Dir = dir
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	return dir
}

func svc(t *testing.T, text string) map[string]*services.Service {
	t.Helper()
	m, err := services.Parse(t.TempDir(), text)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func failed(steps []Step) []Step {
	var out []Step
	for _, s := range steps {
		if !s.OK {
			out = append(out, s)
		}
	}
	return out
}

func TestRehearsalPrivguardStrictTree(t *testing.T) {
	repo := gitRepo(t, map[string]string{
		"a.go":                  "package a\n",
		"doc/leak.md":           "see " + "/Us" + "ers/someone/work for it\n",
		"annotated.md":          "path " + "/Us" + "ers/x/y // privguard:allow rule-definition\n",
		".privguard/allow.yaml": "reasons:\n  - id: rule-definition\n    why: test\n",
		"blob.go":               "package b\x00\x01\n",
		"novel.zzz":             "plain text\n",
	})
	dir := t.TempDir()
	if err := Checkout(context.Background(), repo, "main", dir); err != nil {
		t.Fatal(err)
	}
	st := StrictTree(context.Background(), dir, nil)
	if st.OK || st.Stage != StageTree {
		t.Fatalf("want failed tree stage, got %+v", st)
	}
	for _, want := range []string{"doc/leak.md", "blob.go"} {
		if !strings.Contains(st.Detail, want) {
			t.Errorf("detail lacks %s: %s", want, st.Detail)
		}
	}
	for _, bad := range []string{"annotated.md", "novel.zzz", "a.go"} {
		if strings.Contains(st.Detail, bad) {
			t.Errorf("detail must not name %s (allow.yaml honoured, known types ignored): %s", bad, st.Detail)
		}
	}
	if st.Class != ClassProject {
		t.Errorf("class = %v", st.Class)
	}
	clean := gitRepo(t, map[string]string{"a.go": "package a\n"})
	d2 := t.TempDir()
	if err := Checkout(context.Background(), clean, "main", d2); err != nil {
		t.Fatal(err)
	}
	if st := StrictTree(context.Background(), d2, nil); !st.OK {
		t.Fatalf("clean tree failed: %+v", st)
	}
}

func TestRehearsalKeeperScratchBuildArtifacts(t *testing.T) {
	repo := gitRepo(t, map[string]string{"main.txt": "x\n"})
	run := func(build, artifacts string) Step {
		m := svc(t, "[services.web]\nway = \"host\"\nrepo = \"o/web\"\nbuild = ["+build+"]\nartifacts = ["+artifacts+"]\nrun = [\"./web\"]\n")
		return ScratchBuild(context.Background(), repo, "main", m["web"], os.Environ())
	}
	if st := run(`"cp main.txt web"`, `"web"`); !st.OK {
		t.Fatalf("good build failed: %+v", st)
	}
	st := run(`"true"`, `"web"`)
	if st.OK || !strings.Contains(st.Detail, "web") {
		t.Fatalf("missing artifact must fail naming it: %+v", st)
	}
	if st := run(`"exit 3"`, `"web"`); st.OK {
		t.Fatalf("failing build must fail: %+v", st)
	}
	if _, err := os.Stat(filepath.Join(repo, "web")); err == nil {
		t.Fatal("build leaked into the source repository")
	}
}

func TestRehearsalKeeperStaticImageHealth(t *testing.T) {
	repo := gitRepo(t, map[string]string{
		"compose.yaml": "services:\n  app:\n    image: ${KEEPER_IMAGE}\n",
		"bad.yaml":     "services:\n  app:\n    image: someone/else:1\n",
	})
	dir := t.TempDir()
	if err := Checkout(context.Background(), repo, "main", dir); err != nil {
		t.Fatal(err)
	}
	port := "8081"
	base := "[services.a]\nway = \"docker\"\nrepo = \"o/a\"\nhealth = \"http://127.0.0.1:" + port + "/h\"\n"
	if f := failed(StaticChecks(dir, svc(t, base)["a"], svc(t, base))); len(f) != 0 {
		t.Fatalf("good service failed: %+v", f)
	}
	badCompose := base + "compose = \"bad.yaml\"\n"
	if f := failed(StaticChecks(dir, svc(t, badCompose)["a"], svc(t, badCompose))); len(f) != 1 || !strings.Contains(f[0].Detail, "image") {
		t.Fatalf("compose not using the keeper image must fail on image: %+v", f)
	}
	two := base + "[services.b]\nway = \"docker\"\nrepo = \"o/b\"\nhealth = \"http://localhost:" + port + "/h\"\n"
	all := svc(t, two)
	if f := failed(StaticChecks(dir, all["a"], all)); len(f) != 1 || !strings.Contains(f[0].Detail, port) {
		t.Fatalf("shared health port must fail: %+v", f)
	}
}
