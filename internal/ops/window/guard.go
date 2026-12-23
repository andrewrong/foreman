package window

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"mvdan.cc/sh/v3/syntax"
)

// The read guard of a requirement window (D-583), the `window _guard <id>`
// PreToolUse hook. Reading project code and logs line by line costs the
// window's own context, so the main session's rule applies: bulk reads go to a
// Sonnet subagent, the window keeps the conclusions, and only spot checks of at
// most spotLines lines pass. Subagents are not guarded: they are where the
// reading belongs. Any doubt blocks (exit 2), because exit 1 would not.

const spotLines = 15

// guardMatcher is the set of tools the hook is called for.
const guardMatcher = "Bash|Monitor|Read|Grep|Glob"

var (
	plainRE     = regexp.MustCompile(`^\d+$`)
	imageRE     = regexp.MustCompile(`(?i)\.(png|jpe?g|gif|pdf)$`)
	sedRangeRE  = regexp.MustCompile(`^(\d+)(?:,(\d+))?p$`)
	sedWriteRE  = regexp.MustCompile(`(^|[;{]\s*)[\d$,]*[rRwW]\s|[/|#][gpI\d]*w\s+\S`)
	awkFilesRE  = regexp.MustCompile(`getline|system\s*\(|>\s*"|\|\s*"`)
	gitPatchRE  = regexp.MustCompile(`^(-p|-u|-U\d*|-[SGL].*|-c|--cc|--patch.*|--unified.*|--output.*|--ext-diff|--textconv|-W|--word-diff.*|--no-index|--raw-.*)$`)
	gitBriefRE  = regexp.MustCompile(`^(--stat|--shortstat|--numstat|--name-only|--name-status|-s|--no-patch|--quiet|--exit-code)`)
	grepRecurRE = regexp.MustCompile(`^-[A-Za-z]*[rR]|^--recursive|^--include`)
)

// wordIn tells whether s is one of the space-separated words.
func wordIn(words, s string) bool { return slices.Contains(strings.Fields(words), s) }

// denied is a refusal; the text is for the model.
type denied string

func (d denied) Error() string { return string(d) }

// guard checks the tool calls of one requirement window.
type guard struct {
	e    Env
	free []string // directories the window may read freely
	cwd  string
	vars map[string]string
	spot int
	err  error
}

func newGuard(id string, e Env, cwd string) *guard {
	g := &guard{e: e, cwd: cwd, vars: map[string]string{}}
	for _, kv := range e.Environ {
		if k, v, ok := strings.Cut(kv, "="); ok {
			g.vars[k] = v
		}
	}
	g.vars["HOME"] = e.UserHome
	// The window's own state, state-archive and role.md, the drafts and scratch
	// files under TMPDIR, the inbox, and claude's own skills and transcripts.
	for _, d := range []string{windowDir(e.Home, id), filepath.Join(e.Home, "inbox"), "/tmp", "/dev",
		filepath.Join(e.UserHome, ".claude"), g.vars["TMPDIR"]} {
		if d != "" {
			g.free = append(g.free, resolve(d))
		}
	}
	return g
}

func (g *guard) isFree(path string) bool {
	if !filepath.IsAbs(path) {
		path = filepath.Join(g.cwd, path)
	}
	p := resolve(path)
	for _, d := range g.free {
		if p == d || strings.HasPrefix(p, d+"/") {
			return true
		}
	}
	return false
}

// path expands ~ and the variables of the hook's environment; a word that is
// still dynamic is never free.
func (g *guard) path(p string) string {
	if p == "~" || strings.HasPrefix(p, "~/") {
		p = g.e.UserHome + p[1:]
	}
	return p
}

func (g *guard) needFree(what string, files []string) {
	for _, f := range files {
		if f == "" || f == "-" || (strings.HasPrefix(f, "-") && f != "-") {
			continue
		}
		if f = g.path(f); strings.Contains(f, "$") || !g.isFree(f) {
			g.deny(what + " reads " + f)
		}
	}
}

func (g *guard) deny(why string) {
	if g.err == nil {
		g.err = denied(why)
	}
}

// word renders one shell word; a part that is not known statically becomes $.
func (g *guard) word(w *syntax.Word) string {
	var sb strings.Builder
	var part func(p syntax.WordPart)
	part = func(p syntax.WordPart) {
		switch p := p.(type) {
		case *syntax.Lit:
			sb.WriteString(strings.ReplaceAll(p.Value, `\`, ""))
		case *syntax.SglQuoted:
			sb.WriteString(p.Value)
		case *syntax.DblQuoted:
			for _, q := range p.Parts {
				part(q)
			}
		case *syntax.ParamExp:
			if v, ok := g.vars[p.Param.Value]; ok && p.Exp == nil && p.Index == nil && p.Slice == nil && p.Repl == nil && !p.Length && !p.Excl {
				sb.WriteString(v)
				return
			}
			sb.WriteString("$" + p.Param.Value)
		default:
			sb.WriteString("$")
		}
	}
	for _, p := range w.Parts {
		part(p)
	}
	return sb.String()
}

// command checks one Bash command line, nested ones (substitutions, bash -c)
// included.
func (g *guard) command(cmd string) {
	f, err := syntax.NewParser(syntax.Variant(syntax.LangBash)).Parse(strings.NewReader(cmd), "")
	if err != nil {
		g.deny("the command cannot be parsed (" + err.Error() + ")")
		return
	}
	syntax.Walk(f, func(n syntax.Node) bool {
		if g.err != nil {
			return false
		}
		switch n := n.(type) {
		case *syntax.Stmt:
			for _, r := range n.Redirs {
				if r.Op == syntax.RdrIn && r.Word != nil {
					g.needFree("redirect", []string{g.word(r.Word)})
				}
			}
		case *syntax.CallExpr:
			var argv []string
			for _, w := range n.Args {
				argv = append(argv, g.word(w))
			}
			g.simple(argv)
		}
		return g.err == nil
	})
}

func (g *guard) simple(argv []string) {
	for len(argv) > 0 && wordIn("command nice nohup builtin time exec env", filepath.Base(argv[0])) {
		argv = argv[1:]
		for len(argv) > 0 && strings.Contains(argv[0], "=") && !strings.HasPrefix(argv[0], "-") {
			argv = argv[1:] // env VAR=x prog
		}
	}
	if len(argv) == 0 {
		return
	}
	w, a := filepath.Base(argv[0]), argv[1:]
	switch {
	case w == "cd":
		g.cd(a)
	case w == "git":
		g.git(a)
	case w == "grep" || w == "egrep" || w == "fgrep" || w == "sed" || w == "awk" || w == "jq":
		g.pattern(w, a)
	case w == "find":
		g.find(a)
	case w == "bash" || w == "sh" || w == "zsh":
		for i, x := range a {
			if x == "-c" && i+1 < len(a) {
				g.command(a[i+1]) // look inside
			}
		}
	case wordIn("cat head tail less more nl bat jq strings xxd od cmp diff comm paste sort uniq cut wc", w):
		var files []string
		for _, x := range a {
			if !plainRE.MatchString(x) {
				files = append(files, x)
			}
		}
		g.needFree(w, files)
	}
}

// pattern checks the programs whose first argument is a pattern or script and
// the rest are files: only files outside the free places count, and for sed -n
// only a short line range passes.
func (g *guard) pattern(w string, a []string) {
	for _, x := range a {
		if w != "jq" && (x == "-f" || strings.HasPrefix(x, "--file") || strings.HasPrefix(x, "--from-file")) {
			g.deny(w + " -f")
		}
	}
	script, rest, recursive := g.splitArgs(w, a)
	if recursive && len(rest) == 0 {
		g.deny("recursive grep")
		return
	}
	var outside []string
	for _, x := range rest {
		if x = g.path(x); strings.Contains(x, "$") || !g.isFree(x) {
			outside = append(outside, x)
		}
	}
	switch {
	case len(outside) == 0:
	case w == "sed" && len(a) == 2+len(rest) && a[0] == "-n":
		g.spotCheck(script, len(outside))
	default:
		g.deny(w + " reads " + outside[0])
	}
}

// splitArgs separates the pattern or script from the file arguments.
func (g *guard) splitArgs(w string, a []string) (script string, rest []string, recursive bool) {
	valued := map[string]string{"grep": "-e -m -A -B -C", "awk": "-F -v", "sed": "-e"}
	key := w
	if strings.HasSuffix(w, "grep") {
		key = "grep"
	}
	skip, seen := 0, false
	for _, x := range a {
		switch {
		case x == "":
		case skip > 0:
			skip--
		case w == "jq" && (x == "--arg" || x == "--argjson"):
			skip = 2
		case wordIn(valued[key], x):
			skip, seen = 1, seen || x == "-e"
		case strings.HasPrefix(x, "-") && x != "-":
			recursive = recursive || (strings.HasSuffix(w, "grep") && grepRecurRE.MatchString(x))
		case !seen:
			seen, script = true, x
			if w == "awk" && awkFilesRE.MatchString(x) {
				g.deny("awk touching files by itself")
			}
			if w == "sed" && sedWriteRE.MatchString(x) {
				g.deny("sed r/w")
			}
		default:
			rest = append(rest, x)
		}
	}
	return script, rest, recursive
}

// spotCheck charges a sed -n line-range script over files to the call's budget.
func (g *guard) spotCheck(script string, files int) {
	n := 0
	for _, part := range strings.Split(script, ";") {
		m := sedRangeRE.FindStringSubmatch(strings.TrimSpace(part))
		if m == nil {
			g.deny("sed beyond a line range")
			return
		}
		lo, _ := strconv.Atoi(m[1])
		hi := lo
		if m[2] != "" {
			hi, _ = strconv.Atoi(m[2])
		}
		n += hi - lo + 1
	}
	g.spot += n * files
	if g.spot > spotLines {
		g.deny(fmt.Sprintf("%d lines in one call", g.spot))
	}
}

func (g *guard) git(a []string) {
	for len(a) >= 2 && (a[0] == "-C" || a[0] == "-c" || a[0] == "--no-pager") {
		switch a[0] {
		case "-c":
			g.deny("git -c")
			return
		case "--no-pager":
			a = a[1:]
		default:
			a = a[2:]
		}
	}
	sub, rest := "", []string(nil)
	if len(a) > 0 {
		sub, rest = a[0], a[1:]
	}
	if !wordIn("status log branch worktree diff show ls-remote fetch push merge commit add rev-parse merge-base ls-files ls-tree switch checkout rebase for-each-ref rev-list symbolic-ref remote tag reset cherry clone init", sub) {
		g.deny("git " + sub)
		return
	}
	if sub != "log" && sub != "show" && sub != "diff" {
		return
	}
	brief := false
	for _, r := range rest {
		if gitPatchRE.MatchString(r) {
			g.deny("git " + sub + " with patch text")
		}
		brief = brief || gitBriefRE.MatchString(r)
		if sub == "show" && !strings.HasPrefix(r, "-") && strings.Contains(r, ":") {
			g.deny("git show <rev>:<file>")
		}
	}
	if sub != "log" && !brief {
		g.deny("git " + sub + " without --stat")
	}
}

// tool checks one tool call.
func (g *guard) tool(name string, in map[string]any) {
	str := func(k string) string { s, _ := in[k].(string); return s }
	switch name {
	case "Bash", "Monitor":
		g.command(str("command"))
	case "Read":
		p := g.path(str("file_path"))
		limit, _ := in["limit"].(float64)
		switch {
		case g.isFree(p) || imageRE.MatchString(p):
		case limit < 1 || int(limit) > spotLines:
			g.deny("Read of " + p + " without a limit of at most " + fmt.Sprint(spotLines) + " lines")
		}
	case "Grep", "Glob":
		p := str("path")
		if p == "" {
			p = g.cwd
		}
		if !g.isFree(g.path(p)) {
			g.deny(name + " in " + p)
		}
	}
}

// readGuard is the hook `window _guard <id>`: it reads the hook JSON from stdin
// and exits 2 with the reason on stderr when the call must not run.
func readGuard(id string, e Env) int {
	err := checkCall(id, e)
	if err == nil {
		return 0
	}
	msg := err.Error()
	if !errors.As(err, new(denied)) {
		msg = "guard error, failing closed: " + msg
	}
	fmt.Fprintf(e.Stderr, "[guard] a requirement window does not read project code or logs itself (owner 2026-12-02): %s. "+
		"Have a Sonnet subagent do the reading (Agent tool, model sonnet) and keep only its conclusions. "+
		"A spot check passes: sed -n 'A,Bp' file (<= %d lines per call), or Read with limit <= %d. "+
		"Your own state, state-archive, role.md, $TMPDIR and the foreman CLI stay open.\n", msg, spotLines, spotLines)
	return 2
}

func checkCall(id string, e Env) error {
	if _, err := load(e.Home, id); err != nil {
		return err
	}
	var call struct {
		Tool    string         `json:"tool_name"`
		Input   map[string]any `json:"tool_input"`
		Cwd     string         `json:"cwd"`
		AgentID string         `json:"agent_id"`
	}
	if err := json.NewDecoder(io.LimitReader(e.Stdin, 8<<20)).Decode(&call); err != nil {
		return fmt.Errorf("hook input: %w", err)
	}
	if call.AgentID != "" {
		return nil
	}
	cwd := call.Cwd
	if cwd == "" {
		cwd, _ = os.Getwd()
	}
	g := newGuard(id, e, cwd)
	g.tool(call.Tool, call.Input)
	return g.err
}

func (g *guard) find(a []string) {
	var paths []string
	for _, x := range a {
		if strings.HasPrefix(x, "-") || x == "(" || x == "!" {
			break
		}
		paths = append(paths, x)
	}
	for _, x := range a {
		if x == "-exec" || x == "-execdir" || x == "-ok" || x == "-okdir" {
			g.deny("find -exec")
		}
	}
	if len(paths) == 0 {
		paths = []string{"."}
	}
	g.needFree("find", paths)
}

func (g *guard) cd(a []string) {
	d := g.e.UserHome
	if len(a) > 0 {
		d = g.path(a[0])
	}
	if strings.Contains(d, "$") || d == "-" {
		g.deny("cd to an unknown directory")
		return
	}
	if !filepath.IsAbs(d) {
		d = filepath.Join(g.cwd, d)
	}
	g.cwd = resolve(d)
}
