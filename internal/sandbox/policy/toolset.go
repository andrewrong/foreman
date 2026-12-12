package policy

import (
	"path"
	"regexp"
	"slices"
	"sort"
	"strings"
)

// ToolUse is one program a project runs and the place that named it (D-383).
type ToolUse struct {
	Tool   string
	Source string // e.g. "go.mod", "mise.toml", "command npx"
	Mise   bool   // declared in mise.toml or .tool-versions: mise provides it (D-085)
}

// ToolTree is a project's file listing at the default branch with a reader, so
// the tool set can be derived from a mirror or a checkout alike.
type ToolTree struct {
	Files []string
	Read  func(path string) (string, error)
}

var miseKeyRE = regexp.MustCompile(`^\s*(?:"([^"]+)"|'([^']+)'|([A-Za-z0-9_.:/@-]+))\s*=`)

// ParseMiseTools returns the [tools] keys of one mise.toml; a key like
// "npm:pnpm" or "aqua:astral-sh/uv" also counts under its last element (D-085).
func ParseMiseTools(content string) map[string]bool {
	out := map[string]bool{}
	inTools := false
	for _, line := range strings.Split(content, "\n") {
		t := strings.TrimSpace(line)
		if strings.HasPrefix(t, "[") {
			inTools = t == "[tools]"
			continue
		}
		if m := miseKeyRE.FindStringSubmatch(line); inTools && m != nil {
			name := m[1] + m[2] + m[3]
			out[name] = true
			if i := strings.LastIndexAny(name, ":/"); i >= 0 {
				out[name[i+1:]] = true
			}
		}
	}
	return out
}

// miseAliases are the programs a mise tool brings along.
func miseAliases() map[string][]string {
	return map[string][]string{
		"rust":   {"cargo", "rustc", "rustup", "rustfmt", "cargo-clippy", "clippy-driver"},
		"node":   {"npm", "npx", "corepack"},
		"python": {"python3", "pip"},
	}
}

// fileTools maps a toolchain file's base name to the programs it implies.
func fileTools() map[string][]string {
	return map[string][]string{
		"go.mod": {"go"}, "go.work": {"go"},
		"Cargo.toml": {"cargo", "rustc"}, "Cargo.lock": {"cargo"},
		"pyproject.toml": {"uv", "python3"}, "uv.lock": {"uv", "python3"}, "requirements.txt": {"python3"},
		"package.json": {"node", "npm"}, "package-lock.json": {"node", "npm"},
		"pnpm-lock.yaml": {"pnpm", "node"}, "yarn.lock": {"yarn", "node"},
		"bun.lock": {"bun"}, "bun.lockb": {"bun"},
		"Makefile": {"make"}, "makefile": {"make"}, "GNUmakefile": {"make"},
		"justfile": {"just"}, "Justfile": {"just"},
	}
}

var hookIDRE = regexp.MustCompile(`(?m)^\s*-?\s*id:\s*["']?([A-Za-z0-9_.-]+)`)

func isMiseFile(f string) bool {
	switch path.Base(f) {
	case "mise.toml", ".mise.toml", "mise.local.toml":
		return true
	}
	return strings.HasSuffix(f, ".config/mise.toml") || strings.HasSuffix(f, ".config/mise/config.toml") || strings.HasSuffix(f, ".mise/config.toml")
}

// ToolUses derives the tool set of one project (D-383): the tools its mise.toml
// and .tool-versions declare, the programs implied by the toolchain files at
// any depth (lockfiles, go.mod, Cargo.toml, pyproject, Makefile, justfile), the
// hooks of .pre-commit-config.yaml, and the first program of every command it
// runs (l0, ci, acceptance verify). The first source that names a tool is kept,
// except that mise's declaration wins: mise provides that tool, foreman does not
// resolve it.
func ToolUses(tree ToolTree, commands [][]string) []ToolUse {
	files := slices.Clone(tree.Files)
	sort.Strings(files)
	byTool := map[string]*ToolUse{}
	var order []string
	add := func(tool, src string, mise bool) {
		if tool == "" {
			return
		}
		if u, ok := byTool[tool]; ok {
			if mise && !u.Mise {
				u.Source, u.Mise = src, true
			}
			return
		}
		byTool[tool] = &ToolUse{tool, src, mise}
		order = append(order, tool)
	}
	for _, f := range files {
		fileUses(tree, f, add)
	}
	for _, cmd := range commands {
		for _, c := range commandTools(cmd) {
			add(c.tool, "command "+c.via, false)
		}
	}
	markAliases(byTool)
	out := make([]ToolUse, 0, len(order))
	for _, t := range order {
		out = append(out, *byTool[t])
	}
	return out
}

// fileUses reports the tools one tracked file implies through add.
func fileUses(tree ToolTree, f string, add func(tool, src string, mise bool)) {
	base := path.Base(f)
	switch {
	case isMiseFile(f):
		if body, err := tree.Read(f); err == nil {
			for t := range ParseMiseTools(body) {
				add(t, f, true)
			}
		}
	case base == ".tool-versions":
		if body, err := tree.Read(f); err == nil {
			for _, line := range strings.Split(body, "\n") {
				if w := strings.Fields(line); len(w) > 0 && !strings.HasPrefix(w[0], "#") {
					add(w[0], f, true)
				}
			}
		}
	case base == ".pre-commit-config.yaml":
		add("pre-commit", f, false)
		if body, err := tree.Read(f); err == nil {
			for _, m := range hookIDRE.FindAllStringSubmatch(body, -1) {
				add(m[1], f, false)
			}
		}
	default:
		for _, t := range fileTools()[base] {
			add(t, f, false)
		}
	}
}

// markAliases marks the programs a mise-provided tool brings along as covered.
func markAliases(byTool map[string]*ToolUse) {
	for _, u := range byTool {
		if !u.Mise {
			continue
		}
		for _, alias := range miseAliases()[u.Tool] {
			if a, ok := byTool[alias]; ok {
				a.Mise = true
			}
		}
	}
}

type cmdTool struct{ tool, via string }

func shellBuiltins() map[string]bool {
	return map[string]bool{
		"cd": true, "test": true, "echo": true, "true": true, "false": true, "exit": true, "export": true,
		"set": true, "if": true, "then": true, "fi": true, "[": true, "[[": true, "do": true, "done": true,
		"for": true, "while": true, "printf": true, "tee": true, "sh": true, "bash": true, "mise": true,
		"env": true, "command": true, "exec": true, ":": true,
	}
}

var shellSplitRE = regexp.MustCompile(`&&|\|\||[;|\n]`)

// commandTools names the programs one argv runs: its first word after
// VAR=value prefixes; behind `mise exec --` or `env` the program that follows;
// every command of an `sh -c` script. via is how the program was reached.
func commandTools(argv []string) []cmdTool {
	for len(argv) > 0 && strings.Contains(argv[0], "=") && !strings.Contains(argv[0], "/") {
		argv = argv[1:]
	}
	if len(argv) == 0 {
		return nil
	}
	head := argv[0]
	switch {
	case (head == "sh" || head == "bash") && len(argv) >= 3 && argv[1] == "-c":
		var out []cmdTool
		for _, part := range shellSplitRE.Split(argv[2], -1) {
			for _, c := range commandTools(strings.Fields(part)) {
				out = append(out, cmdTool{c.tool, head + " -c"})
			}
		}
		return out
	case head == "mise" || head == "env":
		i := slices.Index(argv, "--")
		if head == "env" {
			i = 0
		}
		if i < 0 || i+1 >= len(argv) {
			return nil
		}
		var out []cmdTool
		for _, c := range commandTools(argv[i+1:]) {
			out = append(out, cmdTool{c.tool, head + " exec"})
		}
		return out
	}
	if strings.Contains(head, "/") || shellBuiltins()[head] {
		return nil
	}
	return []cmdTool{{head, head}}
}
