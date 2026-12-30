package model

import (
	"slices"
	"strings"

	"mvdan.cc/sh/v3/syntax"
)

// IsShellBuiltin reports first words that never need a program on the PATH (D-309).
func IsShellBuiltin(w string) bool {
	switch w {
	case "cd", "test", "[", "[[", "true", "false", ":", "export", "echo", "set", "unset", "exit", "read",
		"alias", "bg", "break", "continue", "declare", "fg", "getopts", "hash", "jobs", "kill", "let", "local",
		"readonly", "return", "times", "typeset", "ulimit", "unalias",
		"source", ".", "printf", "pwd", "eval", "exec", "type", "command", "wait", "umask", "shift", "trap":
		return true
	}
	return false
}

// AcceptancePrograms are the programs an acceptance command starts (D-309), or
// nil when the command does not parse (see ParseAcceptancePrograms).
func AcceptancePrograms(cmd string) []string {
	out, _ := ParseAcceptancePrograms(cmd)
	return out
}

// ParseAcceptancePrograms parses cmd as shell (D-451) and returns the command
// name of every simple command in it, wherever it sits: pipelines, && and ||,
// subshells, command and process substitutions. Redirections are not commands;
// a pure assignment has no command name but its substitutions are walked. Words
// that are not plain literals ($tool, names built from expansions), shell
// builtins and words that are paths (./run.sh, /usr/bin/x), whose lookup is not
// the PATH's, are skipped, as are calls of functions the line defines. Each
// program appears once, in order of first use. The
// error is the parser's reason when the line is not valid shell.
func ParseAcceptancePrograms(cmd string) ([]string, error) {
	calls, err := ShellCalls(cmd, "acceptance")
	if err != nil {
		return nil, err
	}
	var out []string
	seen := map[string]bool{}
	for _, argv := range calls {
		p := argv[0]
		if p == "" || IsShellBuiltin(p) || strings.Contains(p, "/") || seen[p] {
			continue
		}
		seen[p] = true
		out = append(out, p)
	}
	return out, nil
}

// ShellCalls parses script as shell and returns the words of every simple
// command in it, in order, except calls of functions the script defines itself.
// A word built from expansions is "". name leads the parser's error.
func ShellCalls(script, name string) ([][]string, error) {
	file, err := syntax.NewParser().Parse(strings.NewReader(script), name)
	if err != nil {
		return nil, err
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
				if lit, ok := literalWord(w); ok {
					argv[i] = lit
				}
			}
			if len(argv) > 0 {
				calls = append(calls, argv)
			}
		}
		return true
	})
	return slices.DeleteFunc(calls, func(argv []string) bool { return funcs[argv[0]] }), nil
}

// literalWord is the text of w when it is made of literals and quotes only.
func literalWord(w *syntax.Word) (string, bool) {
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
					return "", false
				}
				b.WriteString(l.Value)
			}
		default:
			return "", false
		}
	}
	return b.String(), true
}
