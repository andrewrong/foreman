package rehearse

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/keeper/services"
	"github.com/andrewrong/foreman/internal/privguard"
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
	dir := checkoutOf(t, repo)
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
	d2 := checkoutOf(t, clean)
	if st := StrictTree(context.Background(), d2, nil); !st.OK {
		t.Fatalf("clean tree failed: %+v", st)
	}
}

// D-589: the full-tree rehearsal scan uses the same relaxed rule set as the
// per-PR gate: reserved hosts, env templates, small assets and fake keys pass;
// LAN addresses, real-looking tokens, screenshots and big images still fail.
func TestRehearsalPrivguardRelaxedRules(t *testing.T) {
	pem := "-----BEG" + "IN PRIV" + "ATE KEY-----"
	end := "-----E" + "ND PRIV" + "ATE KEY-----"
	ok := gitRepo(t, map[string]string{
		"a.go":                  "package a\n",
		".env.example":          "URL=http://localhost:3000\nAPI=https://api.example.com:443\n",
		"web/logo.png":          "\x89PNG\x00\x01",
		"web/font.woff2":        "wOF2\x00\x01",
		"doc/run.md":            "db at host.docker.internal:5432 and 0.0.0.0:80\n",
		"t/redact.go":           "x := \"" + pem + "\\nsecret\\n" + end + "\"\n",
		"t/dsn.go":              "dsn := \"postgres://app:" + "pw1pw1pw@local" + "host:5432/db\"\n",
		"t/tok.go":              "t := \"" + "gh" + "p_R7kQ2mX9vL4tP8wZ3bN6cD1fG5hJ0sA2yU9a\" // gitleaks:allow\n",
		".privguard/allow.yaml": "reasons: []\n",
	})
	if st := StrictTree(context.Background(), checkoutOf(t, ok), nil); !st.OK {
		t.Fatalf("relaxed inputs must pass the rehearsal scan: %s", st.Detail)
	}
	bad := gitRepo(t, map[string]string{
		".env":               "A=1\n",
		"web/screenshot.png": "\x89PNG\x00\x01",
		"web/big.png":        "\x89PNG\x00" + strings.Repeat("x", privguard.MaxImageBytes),
		"doc/lan.md":         "host " + "10.20." + "30.40 and " + "100.64." + "1.2\n",
		"t/tok.go":           "t := \"" + "gh" + "p_R7kQ2mX9vL4tP8wZ3bN6cD1fG5hJ0sA2yU9a\"\n",
	})
	st := StrictTree(context.Background(), checkoutOf(t, bad), nil)
	for _, want := range []string{".env", "web/screenshot.png", "web/big.png", "doc/lan.md", "t/tok.go"} {
		if !strings.Contains(st.Detail, want) {
			t.Errorf("detail lacks %s: %s", want, st.Detail)
		}
	}
}

func TestRehearsalKeeperScratchBuildArtifacts(t *testing.T) {
	repo := gitRepo(t, map[string]string{"main.txt": "x\n"})
	run := func(build, artifacts string) Step {
		m := svc(t, "[services.web]\nway = \"host\"\nrepo = \"o/web\"\nbuild = ["+build+"]\nartifacts = ["+artifacts+"]\nrun = [\"./web\"]\n")
		return ScratchBuild(context.Background(), Acc{}, []string{repo}, "main", m["web"])
	}
	if st := run(`"cp", "main.txt", "web"`, `"web"`); !st.OK {
		t.Fatalf("good build failed: %+v", st)
	}
	st := run(`"true"`, `"web"`)
	if st.OK || !strings.Contains(st.Detail, "web") {
		t.Fatalf("missing artifact must fail naming it: %+v", st)
	}
	if st := run(`"false"`, `"web"`); st.OK {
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
	dir := checkoutOf(t, repo)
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

// recAcc records every argv the runner receives, in a plain scratch dir (or
// one with a mise.toml when withMise).
func recAcc(t *testing.T, withMise bool, exec func(argv []string) (string, int, error)) (Acc, *[][]string) {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "web"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if withMise {
		if err := os.WriteFile(filepath.Join(dir, "mise.toml"), []byte("[tools]\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	var got [][]string
	return Acc{
		Environ:  func() []string { return nil },
		LookMise: func() (string, error) { return "/opt/mise", nil },
		Checkout: func(context.Context, []string, string) (string, func(), error) { return dir, func() {}, nil },
		Exec: func(_ context.Context, _ string, _, argv []string) (string, int, error) {
			got = append(got, append([]string(nil), argv...))
			return exec(argv)
		},
	}, &got
}

func TestRehearsalKeeperBuildArgv(t *testing.T) {
	ok := func([]string) (string, int, error) { return "", 0, nil }
	cases := []struct {
		name, build string
		mise        bool
		want        []string
	}{
		{"plain argv", `["go", "build", "-o", "bin/x", "./cmd/x"]`, false, []string{"go", "build", "-o", "bin/x", "./cmd/x"}},
		{"mise-wrapped", `["tools/mise", "install", "--yes"]`, true, []string{"/opt/mise", "exec", "--", "tools/mise", "install", "--yes"}},
		{"shell script", `["/bin/sh", "-c", "make deps && make build"]`, true, []string{"/opt/mise", "exec", "--", "/bin/sh", "-c", "make deps && make build"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			acc, got := recAcc(t, c.mise, ok)
			m := svc(t, "[services.web]\nway = \"host\"\nrepo = \"o/web\"\nbuild = "+c.build+"\nartifacts = [\"web\"]\nrun = [\"./web\"]\n")
			if st := ScratchBuild(context.Background(), acc, nil, "main", m["web"]); !st.OK {
				t.Fatalf("build failed: %+v", st)
			}
			if len(*got) != 1 || strings.Join((*got)[0], "\x00") != strings.Join(c.want, "\x00") {
				t.Fatalf("runner argv = %q, want [%q]", *got, c.want)
			}
		})
	}
}

func TestRehearsalKeeperBuildStartFailureIsForeman(t *testing.T) {
	m := svc(t, "[services.web]\nway = \"host\"\nrepo = \"o/web\"\nbuild = [\"go\", \"build\"]\nartifacts = [\"web\"]\nrun = [\"./web\"]\n")
	acc, _ := recAcc(t, false, func([]string) (string, int, error) { return "", 0, errors.New("fork/exec: no such file") })
	st := ScratchBuild(context.Background(), acc, nil, "main", m["web"])
	if st.OK || st.Class != ClassForeman {
		t.Fatalf("a build that could not start must be a foreman defect: %+v", st)
	}
	acc, _ = recAcc(t, false, func([]string) (string, int, error) { return "boom", 2, nil })
	if st := ScratchBuild(context.Background(), acc, nil, "main", m["web"]); st.OK || st.Class != ClassProject || !strings.Contains(st.Detail, "go build") {
		t.Fatalf("a build that ran and failed is the project's, naming the argv: %+v", st)
	}
}

// D-634: the full-tree scan applies a gitleaks rule's path condition and reads
// a browser version as a version.
func TestRehearsalPrivguardRulePaths(t *testing.T) {
	line := "pass" + "word = \"fake_value_" + "12345\"\n"
	ok := gitRepo(t, map[string]string{"ua.ts": "const ua = 'Chrome/" + "138.0." + "0.0'\n"})
	if st := StrictTree(context.Background(), checkoutOf(t, ok), nil); !st.OK {
		t.Fatalf("rehearsal scan must pass: %s", st.Detail)
	}
	bad := gitRepo(t, map[string]string{"main.tf": line})
	if st := StrictTree(context.Background(), checkoutOf(t, bad), nil); st.OK || !strings.Contains(st.Detail, "hashicorp-tf-password") {
		t.Fatalf("a .tf password must still be refused: %+v", st)
	}
	ts := gitRepo(t, map[string]string{"a.ts": line})
	if st := StrictTree(context.Background(), checkoutOf(t, ts), nil); st.OK || strings.Contains(st.Detail, "hashicorp-tf-password") {
		t.Fatalf("a .ts password is the password rule's finding: %+v", st)
	}
}

// D-635: a password written into code fails the full-tree scan.
func TestRehearsalPrivguardPasswordLiteral(t *testing.T) {
	line := "db_pass" + "word: 'Summer" + "2026!'\n"
	bad := gitRepo(t, map[string]string{"conf/app_test.yaml": line})
	st := StrictTree(context.Background(), checkoutOf(t, bad), nil)
	if st.OK || !strings.Contains(st.Detail, "password-literal") || strings.Contains(st.Detail, "Summer") {
		t.Fatalf("scan = %+v", st)
	}
	ok := gitRepo(t, map[string]string{"a.yaml": "db_pass" + "word: '${DB_PASSWORD}'\n"})
	if st := StrictTree(context.Background(), checkoutOf(t, ok), nil); !st.OK {
		t.Fatalf("a reference must pass: %s", st.Detail)
	}
}
