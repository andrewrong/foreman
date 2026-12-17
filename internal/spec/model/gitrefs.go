package model

import (
	"regexp"
	"strings"

	"mvdan.cc/sh/v3/syntax"
)

// originRevRE matches a git revision that names an origin remote-tracking ref:
// the word starts with origin/ or the ref follows ^, .. or ... (range forms).
var originRevRE = regexp.MustCompile(`(?:^|\^|\.\.\.?)origin/[^/\s]`)

// GitOriginRefs are the revisions in an acceptance command that are origin/*
// remote-tracking refs handed to git (D-489), in order of first use: a literal
// argument of a `git` simple command, before any `--` path separator, such as
// origin/main, origin/HEAD or origin/main...HEAD. The pipeline's session clones
// have no such refs, so git exits 128 on them. Arguments of other programs,
// option values such as --grep=origin/x and paths (docs/origin/x) are not
// revisions. A command that does not parse yields nothing (E-ACC.cmd_parse
// reports it).
func GitOriginRefs(cmd string) []string {
	file, err := syntax.NewParser().Parse(strings.NewReader(cmd), "acceptance")
	if err != nil {
		return nil
	}
	var out []string
	seen := map[string]bool{}
	syntax.Walk(file, func(n syntax.Node) bool {
		call, ok := n.(*syntax.CallExpr)
		if !ok || len(call.Args) == 0 {
			return true
		}
		if name, ok := literalWord(call.Args[0]); !ok || name != "git" {
			return true
		}
		for _, arg := range call.Args[1:] {
			w, ok := literalWord(arg)
			if ok && w == "--" {
				break
			}
			if ok && originRevRE.MatchString(w) && !seen[w] {
				seen[w] = true
				out = append(out, w)
			}
		}
		return true
	})
	return out
}
