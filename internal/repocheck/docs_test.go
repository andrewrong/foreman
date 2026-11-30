package repocheck

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// docPathIgnore on a line of a Markdown file exempts every backticked path on
// that line from TestDocPathsExist (planned files, files outside the repository).
const docPathIgnore = "docpath:ignore"

// docPathIgnoreFile anywhere in a file exempts the whole file: documents that
// describe other repositories (the lessons-from-* notes) cite their paths.
const docPathIgnoreFile = "docpath:ignore-file"

var (
	backtickSpan = regexp.MustCompile("`([^`\n]+)`")
	pathSuffix   = regexp.MustCompile(`(:\d+(-\d+)?|#L?\d+)$`)
	fileExt      = regexp.MustCompile(`\.[A-Za-z][A-Za-z0-9]{0,7}$`)
)

// docPathCandidate reports the repo-relative path a backticked span cites, or
// "" when the span does not look like one. Conservative on purpose: a span
// counts only when it is a single token with a slash and either ends in a slash
// or has a file extension, and it is not a URL, an absolute or home path, a
// glob or template, a flag, or a module path whose first element is a host.
func docPathCandidate(span string) string {
	s := pathSuffix.ReplaceAllString(span, "")
	if s == "" || strings.ContainsAny(s, " \t*?<>{}$()[]|=,;\"'") || !strings.Contains(s, "/") {
		return ""
	}
	if strings.Contains(s, "://") || strings.HasPrefix(s, "/") || strings.HasPrefix(s, "~") ||
		strings.HasPrefix(s, "-") || strings.HasPrefix(s, "..") || strings.HasPrefix(s, ".local/") ||
		strings.HasPrefix(s, "bin/") || strings.HasPrefix(s, "dist/") || strings.HasPrefix(s, "<") {
		return ""
	}
	first := s[:strings.Index(s, "/")]
	if strings.Contains(first, ".") && !strings.HasPrefix(first, ".") { // github.com/..., example.org/...
		return ""
	}
	if !strings.HasSuffix(s, "/") && !fileExt.MatchString(s) {
		return ""
	}
	return strings.TrimPrefix(s, "./")
}

// docPathProblems returns one message per backticked repo path in the
// Markdown text that does not exist under root.
func docPathProblems(root, name string, data []byte) []string {
	var out []string
	if strings.Contains(string(data), docPathIgnoreFile) {
		return nil
	}
	inFence := false
	for i, line := range strings.Split(string(data), "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "```") {
			inFence = !inFence
			continue
		}
		if inFence || strings.Contains(line, docPathIgnore) {
			continue
		}
		for _, m := range backtickSpan.FindAllStringSubmatch(line, -1) {
			p := docPathCandidate(m[1])
			if p == "" {
				continue
			}
			if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(p))); err != nil {
				out = append(out, fmt.Sprintf("%s:%d: cited path %s does not exist (add <!-- %s --> to the line if intended)", name, i+1, p, docPathIgnore))
			}
		}
	}
	return out
}

// TestDocPathsExist: repo-relative paths cited in backticks in docs/**/*.md
// and AGENTS.md must exist.
func TestDocPathsExist(t *testing.T) {
	t.Parallel()
	root := repoRoot(t)
	files := []string{"AGENTS.md"}
	err := filepath.WalkDir(filepath.Join(root, "docs"), func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() && strings.HasSuffix(p, ".md") {
			rel, _ := filepath.Rel(root, p)
			files = append(files, filepath.ToSlash(rel))
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, rel := range files {
		data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
		if err != nil {
			t.Fatal(err)
		}
		for _, p := range docPathProblems(root, rel, data) {
			t.Error(p)
		}
	}
}

func TestDocPathsExistDetectsViolations(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	writeFiles(t, root, map[string]string{"real/file.go": "x", "real/dir/keep": "x"})
	doc := "ok `real/file.go` and `real/dir/` and `real/file.go:12`\n" +
		"gone `real/missing.go` and `real/nodir/`\n" +
		"```\n`real/infence.go`\n```\n" +
		"ignored `real/planned.go` <!-- docpath:ignore -->\n" +
		"not paths: `a/b` `github.com/x/y.go` `https://x.io/a.md` `internal/*/x.go` `go test ./...` `~/a/b.md` `and/or`\n"
	got := docPathProblems(root, "d.md", []byte(doc))
	if len(got) != 2 || !strings.Contains(got[0], "real/missing.go") || !strings.Contains(got[1], "real/nodir/") {
		t.Fatalf("want exactly the two missing paths, got %v", got)
	}
}

// TestToolsAreWired: every script under tools/ must be referenced from the
// pre-commit config, a workflow, AGENTS.md or another tool.
func TestToolsAreWired(t *testing.T) {
	t.Parallel()
	root := repoRoot(t)
	var tools []string
	err := filepath.WalkDir(filepath.Join(root, "tools"), func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			rel, _ := filepath.Rel(root, p)
			tools = append(tools, filepath.ToSlash(rel))
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	read := func(rel string) string {
		b, _ := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
		return string(b)
	}
	sources := map[string]string{".pre-commit-config.yaml": read(".pre-commit-config.yaml"), "AGENTS.md": read("AGENTS.md")}
	if wf, err := filepath.Glob(filepath.Join(root, ".github", "workflows", "*")); err == nil {
		for _, p := range wf {
			rel, _ := filepath.Rel(root, p)
			sources[filepath.ToSlash(rel)] = read(filepath.ToSlash(rel))
		}
	}
	for _, rel := range tools {
		sources[rel] = read(rel)
	}
	for _, rel := range tools {
		wired := false
		for src, text := range sources {
			if src != rel && strings.Contains(text, rel) {
				wired = true
				break
			}
		}
		if !wired {
			t.Errorf("%s is not referenced from .pre-commit-config.yaml, .github/workflows, AGENTS.md or another tool", rel)
		}
	}
}
