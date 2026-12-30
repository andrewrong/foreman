package policy

import (
	"bytes"
	"log/slog"
	"os"
	"strings"
	"testing"
)

// memTree is a ToolTree over a map of path to content.
func memTree(files map[string]string) ToolTree {
	var names []string
	for n := range files {
		names = append(names, n)
	}
	return ToolTree{Files: names, Read: func(p string) (string, error) {
		if c, ok := files[p]; ok {
			return c, nil
		}
		return "", os.ErrNotExist
	}}
}

func usesOf(us []ToolUse) map[string]string {
	m := map[string]string{}
	for _, u := range us {
		m[u.Tool] = u.Source
		if u.Mise {
			m[u.Tool] += " (mise)"
		}
	}
	return m
}

func undeclaredOf(us []Undeclared) map[string]string {
	m := map[string]string{}
	for _, u := range us {
		m[u.Tool] = u.Via
	}
	return m
}

// test:toolcheck-project-tool-set (D-383): a project's tool set comes from its
// mise.toml and .tool-versions, its l0 and ci commands and the toolchain files
// of any root (package.json and lockfiles, go.mod, Cargo.toml, pyproject,
// Makefile, justfile), each with the source that named it; a tool mise manages
// (or brings along, like gofmt with go) is marked.
func TestToolcheckProjectToolSet(t *testing.T) {
	tree := memTree(map[string]string{
		"mise.toml":                   "[tools]\ngo = \"1.27\"\n\"aqua:gitleaks/gitleaks\" = \"8\"\nnode = \"24\"\n",
		".tool-versions":              "uv 0.12.1\n",
		"sdk/typescript/package.json": "{}",
		"sdk/typescript/bun.lock":     "",
		"Cargo.toml":                  "",
		"go.mod":                      "",
		"Makefile":                    "",
		"justfile":                    "",
		".pre-commit-config.yaml":     "repos:\n- hooks:\n  - id: check-yaml\n",
		"README.md":                   "",
	})
	cmds := [][]string{
		{"go", "vet", "./..."},
		{"mise", "exec", "--", "golangci-lint", "run"},
		{"sh", "-c", "gofmt -l . && pytest -q | tee out"},
		{"FOO=1", "npx", "tsc"},
		{"cd", "x"}, {"./scripts/run.sh"},
	}
	got := usesOf(ToolUses(tree, cmds))
	want := map[string]string{
		"go": "mise.toml (mise)", "gitleaks": "mise.toml (mise)", "node": "mise.toml (mise)", "uv": ".tool-versions (mise)",
		"bun": "sdk/typescript/bun.lock", "cargo": "Cargo.toml", "make": "Makefile", "just": "justfile",
		"golangci-lint": "command mise exec", "gofmt": "command sh -c (mise)",
		"pytest": "command sh -c", "npx": "command npx (mise)",
	}
	for tool, src := range want {
		if got[tool] != src {
			t.Errorf("tool %s: source %q, want %q (all: %v)", tool, got[tool], src, got)
		}
	}
	for _, no := range []string{"cd", "./scripts/run.sh", "sh", "mise", "FOO=1", "tee", "pre-commit", "check-yaml"} {
		if _, ok := got[no]; ok {
			t.Errorf("%s is in the tool set", no)
		}
	}
}

// test:toolcheck-undeclared-reported (D-383): a tool that is neither declared
// in the project's mise.toml nor a system tool (/usr/bin, /bin) is reported
// with the hint to declare it there and is never granted; a declared tool and a
// system tool are not reported.
func TestToolcheckUndeclaredReported(t *testing.T) {
	uses := []ToolUse{
		{Tool: "go", Source: "mise.toml", Mise: true},
		{Tool: "sh", Source: "command sh"},
		{Tool: "just", Source: "justfile"},
		{Tool: "golangci-lint", Source: "command mise exec"},
	}
	got := undeclaredOf(CheckTools(uses))
	if len(got) != 2 || got["just"] != "justfile" || got["golangci-lint"] != "command mise exec" {
		t.Fatalf("undeclared %v, want just and golangci-lint only", got)
	}
	for _, u := range CheckTools(uses) {
		if !strings.Contains(u.Hint(), "declare "+u.Tool+" in the project's mise.toml") {
			t.Errorf("hint %q", u.Hint())
		}
	}
}

// test:toolcheck-per-project-report (D-383): every project is checked against
// its own tool set and each finding is logged once with project, tool, source
// and the hint; a changed toolchain file (mise.toml declaring the tool, a new
// lockfile) recomputes the report, drops what is now declared and logs only
// what is new; an unchanged one logs nothing.
func TestToolcheckPerProjectReport(t *testing.T) {
	var buf bytes.Buffer
	r := NewToolReport(slog.New(slog.NewTextHandler(&buf, nil)))
	r.Refresh("alpha", memTree(map[string]string{"justfile": ""}), nil)
	r.Refresh("beta", memTree(map[string]string{"go.mod": "", "mise.toml": "[tools]\ngo = \"1\"\n"}), [][]string{{"gitleaks", "detect"}})
	if g := undeclaredOf(r.Undeclared("alpha")); len(g) != 1 || g["just"] != "justfile" {
		t.Errorf("alpha %v", g)
	}
	if g := undeclaredOf(r.Undeclared("beta")); len(g) != 1 || g["gitleaks"] != "command gitleaks" {
		t.Errorf("beta %v (go is declared)", g)
	}
	out := buf.String()
	for _, w := range []string{"project=alpha", "tool=just", "via=justfile", "project=beta", "tool=gitleaks", "declare just in the project's mise.toml"} {
		if !strings.Contains(out, w) {
			t.Errorf("log lacks %s:\n%s", w, out)
		}
	}
	buf.Reset()
	r.Refresh("alpha", memTree(map[string]string{"justfile": ""}), nil)
	if buf.Len() != 0 {
		t.Errorf("an unchanged toolchain logged again:\n%s", buf.String())
	}
	r.Refresh("alpha", memTree(map[string]string{"justfile": "", "bun.lock": ""}), nil)
	if n := strings.Count(buf.String(), "not declared"); n != 1 || !strings.Contains(buf.String(), "tool=bun") {
		t.Errorf("only the new bun finding is logged once:\n%s", buf.String())
	}
	r.Refresh("alpha", memTree(map[string]string{"justfile": "", "bun.lock": "", "mise.toml": "[tools]\njust = \"1\"\nbun = \"1\"\n"}), nil)
	if g := r.Undeclared("alpha"); len(g) != 0 {
		t.Errorf("declared tools still reported: %v", g)
	}
}

// test:toolcheck-acceptance-programs (D-383): a program an acceptance item
// names is checked when the draft is admitted, before its first run.
func TestToolcheckAcceptancePrograms(t *testing.T) {
	var buf bytes.Buffer
	r := NewToolReport(slog.New(slog.NewTextHandler(&buf, nil)))
	r.Refresh("alpha", memTree(map[string]string{"mise.toml": "[tools]\nnode = \"24\"\n"}), nil)
	r.AddPrograms("alpha", "acceptance R-1", []string{"npx", "gitleaks", "sh"})
	if g := undeclaredOf(r.Undeclared("alpha")); len(g) != 1 || g["gitleaks"] != "acceptance R-1" {
		t.Errorf("undeclared %v", g)
	}
	if !strings.Contains(buf.String(), "via=\"acceptance R-1\"") {
		t.Errorf("log lacks the source:\n%s", buf.String())
	}
}

// D-383: an `sh -c` script is read as
// shell, so syntax, builtins, functions the script defines, their options and
// unexpanded placeholders are never reported as missing tools; a program the
// script really starts, also behind a continuation line, `env` or a nested
// `bash -lc`, still is.
func TestToolcheckShellLinesAreParsed(t *testing.T) {
	var buf bytes.Buffer
	r := NewToolReport(slog.New(slog.NewTextHandler(&buf, nil)))
	script := `set -e
snap() { git ls-files \
  -d; git ls-files; }
trap 'rm -f x' EXIT
{ snap; } >before
( cd sub && mise \
  run build; true)
local_bin=$(pwd)
"$local_bin"/tool; $PM test; {pm} install
case "$1" in -l) wait ;; esac
pdftoppm-zz a.pdf | env -i -u HOME A=/tmp/x gs-zz -q
bash -lc 'qpdf-zz --check a.pdf'`
	r.Refresh("alpha", memTree(nil), [][]string{{"sh", "-c", script}, {"{pm}", "exec", "tsc"}, {"env", "-i", "B=/x", "jq-zz"}})
	got := undeclaredOf(r.Undeclared("alpha"))
	want := []string{"pdftoppm-zz", "gs-zz", "qpdf-zz", "jq-zz"}
	for _, w := range want {
		if got[w] == "" {
			t.Errorf("%s is not reported: %v", w, got)
		}
		delete(got, w)
	}
	delete(got, "git") // a system tool where /usr/bin has it
	if len(got) != 0 {
		t.Errorf("reported as missing tools: %v\n%s", got, buf.String())
	}
}
