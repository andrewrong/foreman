// Package suite tells a whole test suite from a narrower command and plans the
// related tests a coder session runs in its place (D-731). It is pure: files
// and tools are read through the caller.
package suite

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"path"
	"regexp"
	"slices"
	"strings"
)

// Key identifies one suite run on a tree: the directory, the exact command and
// the tools it resolves to. Lockfiles are part of the tree.
func Key(dir string, argv []string, tools string) string {
	raw, _ := json.Marshal([]any{dir, argv, tools})
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:16])
}

// command is one recognised test runner invocation.
type command struct {
	kind   string   // go, cargo, pytest, script, vitest, jest, node
	prefix []string // the words that start the runner, wrappers included
	args   []string // what follows them
}

var assignment = regexp.MustCompile(`^[A-Za-z_]\w*=`)

// takesValue reports a flag of a wrapper (a program that only starts another)
// whose value is the next word.
func takesValue(flag string) bool {
	return slices.Contains([]string{"--with", "--group", "--extra", "--python", "-p", "--package", "-n"}, flag)
}

// program returns the index of the word that names the program words run.
func program(words []string) int {
	i := 0
	skipFlags := func() {
		for i < len(words) && strings.HasPrefix(words[i], "-") {
			if takesValue(words[i]) {
				i++
			}
			i++
		}
	}
	for i < len(words) {
		w, next := path.Base(words[i]), ""
		if i+1 < len(words) {
			next = words[i+1]
		}
		switch {
		case assignment.MatchString(words[i]), w == "exec", w == "time", w == "env":
			i++
		case w == "nice", w == "npx", w == "bunx":
			i++
			skipFlags()
		case w == "timeout":
			i++
			skipFlags()
			i++
		case (w == "pnpm" || w == "npm" || w == "yarn" || w == "bun") && (next == "exec" || next == "x" || next == "dlx"):
			i += 2
			skipFlags()
		case w == "bun" && next == "run" && i+2 < len(words) && slices.Contains([]string{"vitest", "jest", "tsx"}, words[i+2]):
			i += 2
		case (w == "uv" || w == "poetry") && next == "run":
			i += 2
			skipFlags()
		case (w == "python" || w == "python3") && next == "-m":
			i += 2
		case w == "mise" && next == "exec", w == "foreman" && next == "cpu":
			for i < len(words) && words[i] != "--" {
				i++
			}
			i++
		default:
			return i
		}
	}
	return i
}

// recognise reads words as a test runner invocation.
func recognise(words []string) (command, bool) {
	i := program(words)
	if i >= len(words) {
		return command{}, false
	}
	at := func(j int) string {
		if j < len(words) {
			return words[j]
		}
		return ""
	}
	made := func(kind string, n int) (command, bool) {
		pre := slices.Clone(words[:n])
		pre = slices.DeleteFunc(pre, func(w string) bool { return w == "exec" && len(pre) > 0 && pre[0] == "exec" })
		return command{kind: kind, prefix: pre, args: words[n:]}, true
	}
	switch tool := path.Base(words[i]); tool {
	case "go":
		if at(i+1) == "test" {
			return made("go", i+2)
		}
	case "cargo":
		if at(i+1) == "test" {
			return made("cargo", i+2)
		}
		if at(i+1) == "nextest" && at(i+2) == "run" {
			return made("cargo", i+3)
		}
	case "pytest", "py.test":
		return made("pytest", i+1)
	case "npm", "pnpm", "yarn", "bun":
		if at(i+1) == "test" || at(i+1) == "t" && tool == "npm" {
			return made("script", i+2)
		}
		if (at(i+1) == "run" || at(i+1) == "run-script") && at(i+2) == "test" {
			return made("script", i+3)
		}
	case "vitest":
		if at(i+1) == "run" {
			return made("vitest", i+2)
		}
		if at(i+1) != "related" && at(i+1) != "bench" && at(i+1) != "list" {
			return made("vitest", i+1)
		}
	case "jest":
		return made("jest", i+1)
	case "node", "tsx":
		if n := slices.Index(words[i:], "--test"); n >= 0 {
			return made("node", i+n+1)
		}
	}
	return command{}, false
}

// split separates a runner's arguments into flags (with their values) and positionals.
func split(args []string, valued ...string) (flags, pos []string) {
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--":
		case strings.HasPrefix(a, "-"):
			flags = append(flags, a)
			if slices.Contains(valued, a) && i+1 < len(args) {
				i++
				flags = append(flags, args[i])
			}
		case strings.ContainsAny(a, "<>"): // a redirection
		default:
			pos = append(pos, a)
		}
	}
	return flags, pos
}

func has(flags []string, names ...string) bool {
	return slices.ContainsFunc(flags, func(f string) bool {
		name, _, _ := strings.Cut(f, "=")
		return slices.Contains(names, name)
	})
}

func (c command) split() (flags, pos []string) {
	switch c.kind {
	case "go":
		return split(c.args, "-run", "-bench", "-count", "-timeout", "-p", "-parallel", "-tags", "-coverprofile", "-covermode", "-coverpkg", "-exec", "-skip", "-o")
	case "cargo":
		return split(c.args, "-p", "--package", "--features", "--target", "--manifest-path", "-j", "--jobs", "--profile", "--exclude", "--color", "--test", "--bin", "--example")
	case "pytest":
		return split(c.args, "-k", "-m", "-n", "-p", "-c", "-o", "--rootdir", "--maxfail", "--tb", "--ignore", "--deselect")
	case "node":
		return split(c.args, "--import", "--require", "-r", "--loader", "--test-reporter", "--test-reporter-destination", "--test-concurrency", "--test-name-pattern")
	case "jest":
		return split(c.args, "-t", "-c", "--config", "--testNamePattern")
	}
	return split(c.args)
}

var (
	nodeTest   = regexp.MustCompile(`(^|/)(__tests__/[^/]+|test-[^/]*|[^/]*[._-](test|spec))\.[cm]?[jt]sx?$`)
	pythonTest = regexp.MustCompile(`(^|/)(test_[^/]*|[^/]*_test)\.py$`)
)

func matching(files []string, re *regexp.Regexp) (out []string) {
	for _, f := range files {
		if re.MatchString(f) && !strings.Contains(f, "node_modules/") {
			out = append(out, f)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// nearlyAll reports whether n of the total test files are nearly all of them.
func nearlyAll(n, total int) bool { return total >= 5 && n*5 >= total*4 }

func glob(pattern string) *regexp.Regexp {
	q := regexp.QuoteMeta(strings.TrimPrefix(strings.Trim(pattern, `"'`), "./"))
	q = strings.NewReplacer(`\*\*/`, `(?:.*/)?`, `\*\*`, `.*`, `\*`, `[^/]*`, `\?`, `[^/]`).Replace(q)
	return regexp.MustCompile("^" + q + "$")
}

// listing reports a shell expansion that lists files, not a change.
func listing(word string) bool {
	w := strings.TrimLeft(word, "\"'$(` ")
	return w != strings.Trim(word, " ") && (strings.HasPrefix(w, "ls ") || strings.HasPrefix(w, "find ") || strings.HasPrefix(w, "git ls-files"))
}

// covers reports whether the positionals name all or nearly all of tests.
func covers(pos, tests []string) bool {
	n := map[string]bool{}
	for _, p := range pos {
		p = strings.TrimSuffix(strings.TrimPrefix(strings.Trim(p, `"'`), "./"), "/")
		if listing(p) {
			return true
		}
		if strings.ContainsAny(p, "*?") {
			if len(tests) == 0 && strings.HasPrefix(path.Base(p), "*") {
				return true
			}
			re := glob(p)
			matched := 0
			for _, t := range tests {
				if re.MatchString(t) {
					n[t], matched = true, matched+1
				}
			}
			if matched == len(tests) && matched > 0 && strings.HasPrefix(path.Base(p), "*") {
				return true
			}
			continue
		}
		for _, t := range tests {
			if t == p || strings.HasPrefix(t, p+"/") {
				n[t] = true
			}
		}
	}
	return nearlyAll(len(n), len(tests))
}

// whole reports whether c runs a whole suite over the files of its directory.
func (c command) whole(files []string) bool {
	flags, pos := c.split()
	switch c.kind {
	case "go":
		return !has(flags, "-run", "-list") && slices.ContainsFunc(pos, func(p string) bool { return p == "./..." || p == "..." || p == "all" })
	case "cargo":
		return !has(flags, "-p", "--package", "--test", "--bin", "--example") && len(pos) == 0
	case "pytest":
		if has(flags, "-k") || slices.Contains(flags, "-m") && !strings.HasPrefix(c.args[slices.Index(c.args, "-m")+1], "not ") {
			return false
		}
		return len(pos) == 0 || slices.ContainsFunc(pos, func(p string) bool {
			return slices.Contains([]string{".", "test", "tests"}, strings.TrimSuffix(p, "/"))
		}) || covers(pos, matching(files, pythonTest))
	case "script":
		return !slices.ContainsFunc(pos, func(p string) bool { return strings.Contains(p, ".") })
	case "vitest":
		return len(pos) == 0
	case "jest":
		return len(pos) == 0 && !has(flags, "-t", "--testNamePattern", "--findRelatedTests", "--onlyChanged", "-o", "--changedSince")
	case "node":
		return !has(flags, "--test-name-pattern") && (len(pos) == 0 || covers(pos, matching(files, nodeTest)))
	}
	return false
}

// part is one command of a shell script and the operator that follows it.
type part struct {
	words []string
	op    string
}

// parts splits a shell script into commands; quotes and $( ) stay inside a word.
func parts(script string) []part {
	var out []part
	var cur part
	var word strings.Builder
	depth, quote := 0, byte(0)
	flush := func() {
		if word.Len() > 0 {
			cur.words = append(cur.words, word.String())
			word.Reset()
		}
	}
	for i := 0; i < len(script); i++ {
		ch := script[i]
		switch {
		case quote != 0:
			if ch == quote {
				quote = 0
			}
		case ch == '\'' || ch == '"' || ch == '`':
			quote = ch
		case ch == '(':
			depth++
		case ch == ')':
			depth--
		case depth > 0:
		case ch == ' ' || ch == '\t':
			flush()
			continue
		case ch == '&' && (strings.HasSuffix(word.String(), ">") || i+1 < len(script) && script[i+1] == '>'):
		case ch == ';' || ch == '\n' || ch == '&' || ch == '|':
			flush()
			op := string(ch)
			if i+1 < len(script) && script[i+1] == ch && (ch == '&' || ch == '|') {
				op, i = op+op, i+1
			}
			cur.op = op
			out, cur = append(out, cur), part{}
			continue
		}
		word.WriteByte(ch)
	}
	flush()
	if len(cur.words) > 0 {
		out = append(out, cur)
	}
	return out
}

// script is the text a "sh -c" command runs.
func script(argv []string) (string, bool) {
	if len(argv) >= 3 && slices.Contains([]string{"sh", "bash", "zsh"}, path.Base(argv[0])) &&
		strings.HasPrefix(argv[1], "-") && strings.HasSuffix(argv[1], "c") {
		return argv[2], true
	}
	return "", false
}

// commands are the word lists argv runs.
func commands(argv []string) []part {
	if s, ok := script(argv); ok {
		return parts(s)
	}
	return []part{{words: argv}}
}

// Whole reports whether argv runs a whole test suite; files are those of the
// directory it runs in.
func Whole(argv, files []string) bool {
	return slices.ContainsFunc(commands(argv), func(p part) bool {
		c, ok := recognise(p.words)
		return ok && c.whole(files)
	})
}

// Tests reports whether argv runs any test runner.
func Tests(argv []string) bool {
	return slices.ContainsFunc(commands(argv), func(p part) bool {
		_, ok := recognise(p.words)
		return ok
	})
}
