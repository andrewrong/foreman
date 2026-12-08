package repocheck

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// golangciCmd builds a golangci-lint run command from its launcher (the binary
// or "go tool golangci-lint"), passing --allow-serial-runners so concurrent
// runs wait for the tool's lock instead of aborting.
func golangciCmd(launcher []string, runArgs ...string) *exec.Cmd {
	argv := append(slices.Clone(launcher), "run", "--allow-serial-runners")
	argv = append(argv, runArgs...)
	return exec.Command(argv[0], argv[1:]...)
}

// TestGolangciLint is check:golangci-lint (D-078): the pinned golangci-lint
// (go.mod tool directive) with the repository's .golangci.yml, which enables
// only gochecknoglobals (MD-13), gocognit (MD-14) and forbidigo (C-05).
func TestGolangciLint(t *testing.T) {
	t.Parallel()
	// CI runs golangci-lint as its own job, in parallel with the tests: it is a
	// whole-module analysis that would otherwise hold this package near the C-06
	// budget. Locally (and in the pre-commit hook) it runs as before.
	if os.Getenv("FOREMAN_LINT_JOB") == "separate" {
		t.Skip("golangci-lint runs in the CI lint job")
	}
	cmd := golangciCmd([]string{"go", "tool", "golangci-lint"}, "./...")
	cmd.Dir = repoRoot(t)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("golangci-lint found problems (MD-13, MD-14, C-05): %v\n%s", err, out)
	}
}

// The repository's configuration rejects a mutable package variable, a
// function whose cognitive complexity exceeds 30, time.Sleep or time.Now in a test, and accepts the allowed
// forms (an error value, a compiled regexp, a function returning the table).
func TestGolangciLintDetectsViolations(t *testing.T) {
	t.Parallel()
	if os.Getenv("FOREMAN_LINT_JOB") == "separate" {
		t.Skip("golangci-lint runs in the CI lint job")
	}
	root := repoRoot(t)
	which, err := exec.Command("go", "tool", "-n", "golangci-lint").Output()
	if err != nil {
		t.Fatalf("go tool -n golangci-lint: %v", err)
	}
	bin := strings.TrimSpace(string(which))
	run := func(name, src string) (string, error) {
		dir := t.TempDir()
		writeFiles(t, dir, map[string]string{"go.mod": "module example.com/lintfix\n\ngo 1.27\n", name: src})
		cmd := golangciCmd([]string{bin}, "--config", filepath.Join(root, ".golangci.yml"), "./...")
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GOFLAGS=-mod=mod", "GOPROXY=off")
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	var deep strings.Builder
	deep.WriteString("package p\n\nfunc deep(n int) int {\n\tt := 0\n")
	for i := 0; i < 8; i++ {
		deep.WriteString("\tif n > 0 {\n\t\tfor j := 0; j < n; j++ {\n\t\t\tif j%2 == 0 {\n\t\t\t\tt++\n\t\t\t}\n\t\t}\n\t}\n")
	}
	deep.WriteString("\treturn t\n}\n")
	cases := []struct {
		name, file, src, want string // want empty: the file must pass
	}{
		{"mutable global", "p.go", "package p\n\nvar table = map[string]bool{\"a\": true}\n\nfunc use() bool { return table[\"a\"] }\n", "gochecknoglobals"},
		{"complex function", "p.go", deep.String(), "gocognit"},
		{"sleep in test", "p_test.go", "package p\n\nimport (\n\t\"testing\"\n\t\"time\"\n)\n\nfunc TestP(t *testing.T) {\n\ttime.Sleep(1)\n}\n", "forbidigo"},
		{"real clock in test", "p_test.go", "package p\n\nimport (\n\t\"testing\"\n\t\"time\"\n)\n\nfunc TestP(t *testing.T) {\n\t_ = time.Now()\n}\n", "forbidigo"},
		{"real clock outside tests", "p.go", "package p\n\nimport \"time\"\n\nfunc now() time.Time { return time.Now() }\n", ""},
		{"allowed forms", "p.go", "package p\n\nimport (\n\t\"errors\"\n\t\"regexp\"\n)\n\nvar ErrX = errors.New(\"x\")\n\nvar re = regexp.MustCompile(`a+`)\n\nfunc table() map[string]bool { return map[string]bool{\"a\": true} }\n\nfunc use() (bool, error) { return re.MatchString(\"a\") && table()[\"a\"], ErrX }\n", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			out, err := run(c.file, c.src)
			switch {
			case c.want == "" && err != nil:
				t.Errorf("clean source rejected: %v\n%s", err, out)
			case c.want != "" && (err == nil || !strings.Contains(out, c.want)):
				t.Errorf("want a %s finding, got err=%v\n%s", c.want, err, out)
			}
		})
	}
}
