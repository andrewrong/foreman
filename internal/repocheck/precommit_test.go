package repocheck

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

type preCommitHook struct {
	ID       string `yaml:"id"`
	Name     string `yaml:"name"`
	Entry    string `yaml:"entry"`
	Language string `yaml:"language"`
}

type preCommitFile struct {
	Repos []struct {
		Repo  string          `yaml:"repo"`
		Rev   string          `yaml:"rev"`
		Hooks []preCommitHook `yaml:"hooks"`
	} `yaml:"repos"`
}

// preCommitProblems checks that data is a well-formed configuration for the
// pre-commit framework: a top-level repos list, every remote repo pinned by a
// rev that is a tag or commit (not a branch name), every hook with an id,
// every local hook with name, entry and language, and every `language: system`
// hook's entry starting with an executable that is found (found reports it) or is go or bash. It asserts
// nothing about which hooks exist (C-07).
func preCommitProblems(data []byte, found func(string) bool) []string {
	var f preCommitFile
	if err := yaml.Unmarshal(data, &f); err != nil {
		return []string{"not valid YAML: " + err.Error()}
	}
	if len(f.Repos) == 0 {
		return []string{"top-level `repos` list is missing or empty"}
	}
	var out []string
	for _, r := range f.Repos {
		if r.Repo == "" {
			out = append(out, "a repos entry has no `repo`")
		}
		local := r.Repo == "local"
		if !local && (r.Rev == "" || r.Rev == "main" || r.Rev == "master" || r.Rev == "HEAD") {
			out = append(out, r.Repo+": remote repo must be pinned by a tag or commit `rev`")
		}
		for i, h := range r.Hooks {
			out = append(out, preCommitHookProblems(h, i, local, found)...)
		}
	}
	return out
}

// preCommitHookProblems checks one hook: an id always, and for a local hook
// also name, entry, language and the entry's executable.
func preCommitHookProblems(h preCommitHook, i int, local bool, found func(string) bool) []string {
	var out []string
	label := h.ID
	if label == "" {
		label = fmt.Sprintf("hook #%d", i+1)
		out = append(out, label+": missing id")
	}
	if !local {
		return out // a remote hook's name, entry and language come from its repository
	}
	for field, v := range map[string]string{"name": h.Name, "entry": h.Entry, "language": h.Language} {
		if strings.TrimSpace(v) == "" {
			out = append(out, label+": missing "+field)
		}
	}
	if h.Language != "system" || strings.TrimSpace(h.Entry) == "" {
		return out
	}
	if first := strings.Fields(h.Entry)[0]; first != "go" && first != "bash" && !found(first) {
		out = append(out, label+": entry command "+first+" is not on PATH")
	}
	return out
}

func onPath(name string) bool {
	_, err := exec.LookPath(name)
	return err == nil
}

// TestPreCommitConfig is check:pre-commit-config (D-083).
func TestPreCommitConfig(t *testing.T) {
	t.Parallel()
	data, err := os.ReadFile(filepath.Join(repoRoot(t), ".pre-commit-config.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	root := repoRoot(t)
	// A repository script (tools/hooks/...) is found by its path in the repo, not on PATH.
	found := func(name string) bool {
		if strings.Contains(name, "/") {
			fi, err := os.Stat(filepath.Join(root, name))
			return err == nil && fi.Mode().IsRegular() && fi.Mode()&0o111 != 0
		}
		return onPath(name)
	}
	for _, p := range preCommitProblems(data, found) {
		t.Error(p)
	}
}

// The check rejects a malformed file and a system hook whose command does
// not exist, and accepts go and bash without a lookup.
func TestPreCommitConfigRejectsMalformed(t *testing.T) {
	t.Parallel()
	never := func(string) bool { return false }
	for name, tc := range map[string]struct {
		src  string
		want string
	}{
		"not yaml":      {"repos: [", "not valid YAML"},
		"no repos":      {"hooks: []\n", "repos"},
		"missing field": {"repos:\n- repo: local\n  hooks:\n  - id: a\n    name: a\n    language: system\n", "missing entry"},
		"unpinned":      {"repos:\n- repo: https://example.com/x\n  rev: main\n  hooks:\n  - id: a\n", "pinned"},
		"unknown tool":  {"repos:\n- repo: local\n  hooks:\n  - {id: a, name: a, language: system, entry: nosuchtool --x}\n", "not on PATH"},
	} {
		got := strings.Join(preCommitProblems([]byte(tc.src), never), "\n")
		if !strings.Contains(got, tc.want) {
			t.Errorf("%s: problems %q lack %q", name, got, tc.want)
		}
	}
	ok := "repos:\n- repo: https://example.com/x\n  rev: v1.2.3\n  hooks:\n  - id: remote\n" +
		"- repo: local\n  hooks:\n  - {id: a, name: a, language: system, entry: go vet ./...}\n" +
		"  - {id: b, name: b, language: system, entry: \"bash -c true\"}\n  - {id: c, name: c, language: python, entry: whatever}\n"
	if p := preCommitProblems([]byte(ok), never); len(p) != 0 {
		t.Errorf("well-formed file rejected: %v", p)
	}
}
