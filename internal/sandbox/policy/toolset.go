package policy

import (
	"path"
	"regexp"
	"slices"
	"sort"
	"strings"

	"mvdan.cc/sh/v3/syntax"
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
		"go":     {"gofmt"},
		"rust":   {"cargo", "rustc", "rustup", "rustfmt", "cargo-clippy", "clippy-driver"},
		"node":   {"npm", "npx", "corepack"},
		"python": {"python3", "pip"},
		"uv":     {"uvx"},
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

func isMiseFile(f string) bool {
	switch path.Base(f) {
	case "mise.toml", ".mise.toml", "mise.local.toml":
		return true
	}
	return strings.HasSuffix(f, ".config/mise.toml") || strings.HasSuffix(f, ".config/mise/config.toml") || strings.HasSuffix(f, ".mise/config.toml")
}

// ToolUses derives the tool set of one project (D-383): the tools its mise.toml
// and .tool-versions declare, the programs implied by the toolchain files at
// any depth (lockfiles, go.mod, Cargo.toml, pyproject, Makefile, justfile) and
// the first program of every command it runs (l0, ci, acceptance verify). The
// first source that names a tool is kept, except that mise's declaration wins.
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

// shellBuiltins are first words that need no program of the project's own.
func shellBuiltins() map[string]bool {
	out := map[string]bool{}
	for _, w := range strings.Fields(". : [ [[ alias bg break cd command continue declare echo eval exec exit export false fg " +
		"getopts hash jobs kill let local printf pwd read readonly return set shift source test times trap true type " +
		"typeset ulimit umask unalias unset wait do done fi for if then while bash sh mise env tee") {
		out[w] = true
	}
	return out
}

var (
	assignmentRE  = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*\+?=`)
	placeholderRE = regexp.MustCompile(`^\{[a-z_]+\}$`) // {pm}, {root}, {files} of a profile command
)

// commandTools names the programs one argv runs: its first word after
// VAR=value prefixes; behind `mise exec --` or `env` the program that follows;
// every command of an `sh -c` script. via is how the program was reached.
func commandTools(argv []string) []cmdTool {
	for len(argv) > 0 && assignmentRE.MatchString(argv[0]) {
		argv = argv[1:]
	}
	if len(argv) == 0 {
		return nil
	}
	head := argv[0]
	switch head {
	case "sh", "bash":
		script, ok := dashC(argv[1:])
		if !ok {
			return nil
		}
		return via(head+" -c", scriptTools(script))
	case "mise":
		i := slices.Index(argv, "--")
		if i < 0 {
			return nil
		}
		return via(head+" exec", commandTools(argv[i+1:]))
	case "env":
		return via(head+" exec", commandTools(afterEnvOptions(argv[1:])))
	}
	if head == "" || strings.HasPrefix(head, "-") || strings.Contains(head, "/") || placeholderRE.MatchString(head) || shellBuiltins()[head] {
		return nil
	}
	return []cmdTool{{head, head}}
}

func via(how string, found []cmdTool) []cmdTool {
	for i := range found {
		found[i].via = how
	}
	return found
}

// dashC is the script of a shell's -c among its leading options (-c, -lc, -e -c).
func dashC(args []string) (string, bool) {
	for i, a := range args {
		if !strings.HasPrefix(a, "-") || i+1 >= len(args) {
			break
		}
		if !strings.HasPrefix(a, "--") && strings.Contains(a, "c") {
			return args[i+1], true
		}
	}
	return "", false
}

// afterEnvOptions drops env's own options from its arguments.
func afterEnvOptions(args []string) []string {
	for len(args) > 0 && strings.HasPrefix(args[0], "-") {
		n := 1
		if args[0] == "-u" || args[0] == "-C" || args[0] == "-P" {
			n = 2
		}
		args = args[min(n, len(args)):]
	}
	return args
}

// scriptTools names the programs of every simple command of a shell script,
// except the functions the script defines itself and names built from
// expansions. A script that does not parse names none.
func scriptTools(script string) []cmdTool {
	file, err := syntax.NewParser().Parse(strings.NewReader(script), "")
	if err != nil {
		return nil
	}
	funcs := map[string]bool{}
	var calls [][]string
	syntax.Walk(file, func(n syntax.Node) bool {
		switch x := n.(type) {
		case *syntax.FuncDecl:
			if x.Name != nil {
				funcs[x.Name.Value] = true
			}
		case *syntax.CallExpr:
			argv := make([]string, len(x.Args))
			for i, w := range x.Args {
				argv[i] = literalWord(w)
			}
			calls = append(calls, argv)
		}
		return true
	})
	var out []cmdTool
	for _, argv := range calls {
		if len(argv) > 0 && !funcs[argv[0]] {
			out = append(out, commandTools(argv)...)
		}
	}
	return out
}

// literalWord is the text of w when it is made of literals and quotes only,
// "" otherwise.
func literalWord(w *syntax.Word) string {
	var b strings.Builder
	for _, part := range w.Parts {
		switch x := part.(type) {
		case *syntax.Lit:
			b.WriteString(x.Value)
		case *syntax.SglQuoted:
			b.WriteString(x.Value)
		case *syntax.DblQuoted:
			for _, in := range x.Parts {
				l, ok := in.(*syntax.Lit)
				if !ok {
					return ""
				}
				b.WriteString(l.Value)
			}
		default:
			return ""
		}
	}
	return b.String()
}
