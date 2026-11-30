package repocheck

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// Limits of format-rules F9.
const (
	promptMaxBytes  = 6000
	profileMaxBytes = 6000 // 1.5k tokens at about 4 bytes per token
	rulesTotalBytes = 40000
)

// promptSizeViolations implements F9 on root: every prompts/<role>.md,
// every profiles/*.md short-rule file, AGENTS.md and their total.
func promptSizeViolations(root string) ([]string, error) {
	var out []string
	total := 0
	check := func(rel string, limit int) error {
		data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
		if err != nil {
			return err
		}
		total += len(data)
		if len(data) > limit {
			out = append(out, fmt.Sprintf("%s: %d bytes > %d", rel, len(data), limit))
		}
		return nil
	}
	if err := check("AGENTS.md", agentsMaxBytes); err != nil {
		return nil, err
	}
	for dir, limit := range map[string]int{"prompts": promptMaxBytes, "profiles": profileMaxBytes} {
		names, err := filepath.Glob(filepath.Join(root, dir, "*.md"))
		if err != nil {
			return nil, err
		}
		sort.Strings(names)
		for _, n := range names {
			if err := check(dir+"/"+filepath.Base(n), limit); err != nil {
				return nil, err
			}
		}
	}
	if total > rulesTotalBytes {
		out = append(out, fmt.Sprintf("prompts, profiles and AGENTS.md: %d bytes in total > %d", total, rulesTotalBytes))
	}
	sort.Strings(out)
	return out, nil
}

// TestPromptsSize is check:prompts-size (F9).
func TestPromptsSize(t *testing.T) {
	t.Parallel()
	root := repoRoot(t)
	if _, err := os.Stat(filepath.Join(root, "prompts", "coder.md")); err != nil {
		t.Fatalf("role prompts are expected in prompts/: %v", err)
	}
	v, err := promptSizeViolations(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range v {
		t.Error(s)
	}
}

func TestPromptsSizeDetectsViolations(t *testing.T) {
	t.Parallel()
	big := strings.Repeat("x", 6000)
	base := map[string]string{"AGENTS.md": "x\n", "prompts/a.md": "x\n"}
	cases := map[string]struct {
		files map[string]string
		want  string
	}{
		"prompt":  {map[string]string{"prompts/b.md": big + "x"}, "prompts/b.md: 6001 bytes"},
		"profile": {map[string]string{"profiles/go.md": big + "x"}, "profiles/go.md: 6001 bytes"},
		"agents":  {map[string]string{"AGENTS.md": big + "x"}, "AGENTS.md: 6001 bytes"},
		"total": {map[string]string{"prompts/b.md": big, "prompts/c.md": big, "prompts/d.md": big,
			"profiles/a.md": big, "profiles/b.md": big, "profiles/c.md": big, "profiles/d.md": big}, "in total > 40000"},
		"ok": {map[string]string{"prompts/b.md": big}, ""},
	}
	for name, c := range cases {
		root := t.TempDir()
		writeFiles(t, root, base)
		writeFiles(t, root, c.files)
		v, err := promptSizeViolations(root)
		if err != nil {
			t.Fatal(err)
		}
		joined := strings.Join(v, "\n")
		if c.want == "" && len(v) != 0 || c.want != "" && !strings.Contains(joined, c.want) {
			t.Errorf("%s: violations %q, want %q", name, joined, c.want)
		}
	}
}
