package model

import (
	"strings"

	"mvdan.cc/sh/v3/syntax"
)

// shellBuiltins are first words that never need a program on the PATH (D-309).
func isShellBuiltin(w string) bool {
	switch w {
	case "cd", "test", "[", "[[", "true", "false", ":", "export", "echo", "set", "unset", "exit", "read",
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
// the PATH's, are skipped, as are calls of functions the line defines. Each program appears once, in order of first use. The
// error is the parser's reason when the line is not valid shell.
func ParseAcceptancePrograms(cmd string) ([]string, error) {
	file, err := syntax.NewParser().Parse(strings.NewReader(cmd), "acceptance")
	if err != nil {
		return nil, err
	}
	var out []string
	seen := map[string]bool{}
	funcs := map[string]bool{} // defined by the line itself: not programs
	syntax.Walk(file, func(n syntax.Node) bool {
		if f, ok := n.(*syntax.FuncDecl); ok && f.Name != nil {
			funcs[f.Name.Value] = true
		}
		return true
	})
	syntax.Walk(file, func(n syntax.Node) bool {
		call, ok := n.(*syntax.CallExpr)
		if !ok || len(call.Args) == 0 {
			return true
		}
		p, ok := literalWord(call.Args[0])
		if !ok || p == "" || isShellBuiltin(p) || funcs[p] || strings.Contains(p, "/") || seen[p] {
			return true
		}
		seen[p] = true
		out = append(out, p)
		return true
	})
	return out, nil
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
