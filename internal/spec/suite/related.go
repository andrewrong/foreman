package suite

import (
	"encoding/json"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/BurntSushi/toml"
)

// Input is what Session reads the checkout through.
type Input struct {
	Files, Changed []string // relative to the command's directory
	// Share is the session's CPU share (FOREMAN_CPU_SHARE); "" sets no node test concurrency.
	Share string
	// Scratch is a directory a selector may write its graph into.
	Scratch string
	Read    func(path string) ([]byte, error) // a file of the directory, or one under Scratch
	Run     func(argv []string) ([]byte, error)
}

// Session is argv as a coder session runs it: without the whole suites in it,
// each replaced by the tests related to the change. dropped says a suite was
// left out.
func Session(argv []string, in Input) (cmds [][]string, dropped bool) {
	ps := commands(argv)
	var suites []command
	var kept []string
	simple := true
	for i := 0; i < len(ps); {
		// A pipeline goes or stays as one.
		j := i
		for j+1 < len(ps) && ps[j].op == "|" {
			j++
		}
		var found []command
		var text []string
		for _, p := range ps[i : j+1] {
			if c, ok := recognise(p.words); ok && c.whole(in.Files) {
				found = append(found, c)
			}
			text = append(text, strings.Join(p.words, " "))
			if p.op == "||" || p.op == "&" || len(p.words) > 0 && slices.Contains([]string{"if", "for", "while", "case", "{", "then", "do"}, p.words[0]) {
				simple = false
			}
		}
		if len(found) == 0 {
			kept = append(kept, strings.Join(text, " | "))
		}
		suites, i = append(suites, found...), j+1
	}
	if len(suites) == 0 {
		return [][]string{argv}, false
	}
	if _, ok := script(argv); ok && simple && len(kept) > 0 {
		cmds = append(cmds, []string{argv[0], argv[1], strings.Join(kept, " && ")})
	}
	for _, c := range suites {
		if r := c.related(in); r != nil {
			cmds = append(cmds, r)
		}
	}
	return cmds, true
}

// related is the command that runs the tests of c related to the change, or nil.
func (c command) related(in Input) []string {
	switch c.kind {
	case "go":
		return c.goPackages(in)
	case "cargo":
		return c.crates(in)
	case "pytest":
		return c.pytest(in)
	case "script":
		return c.script(in)
	case "vitest":
		return js(c.prefix[:len(c.prefix)-trailing(c.prefix, "vitest", "run")], []string{"vitest", "related", "--run", "--passWithNoTests"}, in)
	case "jest":
		return js(c.prefix[:len(c.prefix)-trailing(c.prefix, "jest")], []string{"jest", "--passWithNoTests", "--findRelatedTests"}, in)
	case "node":
		return c.node(in)
	}
	return nil
}

// trailing counts the words at the end of prefix that are among names.
func trailing(prefix []string, names ...string) (n int) {
	for n < len(prefix) && slices.Contains(names, path.Base(prefix[len(prefix)-1-n])) {
		n++
	}
	return n
}

var jsFile = regexp.MustCompile(`\.([cm]?[jt]sx?|vue|svelte)$`)

// js names the changed sources to a selector of the runner's own.
func js(prefix, selector []string, in Input) []string {
	var changed []string
	for _, f := range in.Changed {
		if jsFile.MatchString(f) && slices.Contains(in.Files, f) {
			changed = append(changed, f)
		}
	}
	if len(changed) == 0 {
		return nil
	}
	return slices.Concat(prefix, selector, changed)
}

func (c command) goPackages(in Input) []string {
	var dirs []string
	for _, f := range in.Changed {
		d := path.Dir(f)
		if !strings.HasSuffix(f, ".go") || strings.Contains("/"+d+"/", "/testdata/") || strings.Contains("/"+d+"/", "/vendor/") {
			continue
		}
		if slices.ContainsFunc(in.Files, func(o string) bool { return strings.HasSuffix(o, ".go") && path.Dir(o) == d }) {
			if d != "." {
				d = "./" + d
			}
			dirs = append(dirs, d)
		}
	}
	slices.Sort(dirs)
	if dirs = slices.Compact(dirs); len(dirs) == 0 {
		return nil
	}
	flags, _ := c.split()
	return slices.Concat(c.prefix, flags, dirs)
}

// crates tests the packages that own the changed Rust files.
func (c command) crates(in Input) []string {
	var names []string
	for _, f := range in.Changed {
		if !strings.HasSuffix(f, ".rs") && path.Base(f) != "Cargo.toml" {
			continue
		}
		for d := path.Dir(f); ; d = path.Dir(d) {
			var m struct{ Package struct{ Name string } }
			if raw, err := in.Read(path.Join(d, "Cargo.toml")); err == nil && toml.Unmarshal(raw, &m) == nil && m.Package.Name != "" {
				names = append(names, m.Package.Name)
				break
			}
			if d == "." {
				break
			}
		}
	}
	slices.Sort(names)
	if names = slices.Compact(names); len(names) == 0 {
		return nil
	}
	flags, _ := c.split()
	out := slices.Clone(c.prefix)
	for i := 0; i < len(flags); i++ {
		switch flags[i] {
		case "--exclude":
			i++
		case "--workspace", "--all":
		default:
			out = append(out, flags[i])
		}
	}
	for _, n := range names {
		out = append(out, "-p", n)
	}
	return out
}

// selected are the changed tests and those whose dependencies include a changed file.
func selected(tests, changed []string, deps map[string][]string) (out []string) {
	for _, t := range tests {
		seen := map[string]bool{t: true}
		for queue := []string{t}; len(queue) > 0; queue = queue[1:] {
			if slices.Contains(changed, queue[0]) {
				out = append(out, t)
				break
			}
			for _, d := range deps[queue[0]] {
				if !seen[d] {
					seen[d], queue = true, append(queue, d)
				}
			}
		}
	}
	return out
}

// pytest selects with ruff's import graph; without it only changed tests run.
func (c command) pytest(in Input) []string {
	tests := matching(in.Files, pythonTest)
	var deps map[string][]string
	runner := program(c.prefix)
	raw, err := in.Run(slices.Concat(c.prefix[:runner], []string{"ruff", "analyze", "graph", "--direction", "dependencies", "."}))
	if err != nil || json.Unmarshal(raw, &deps) != nil {
		deps = nil
	}
	sel := selected(tests, in.Changed, deps)
	if len(sel) == 0 {
		return nil
	}
	flags, _ := c.split()
	return slices.Concat(c.prefix, flags, sel)
}

// graph is the import graph of the node tests, from esbuild (it ships with tsx).
func graph(tests []string, in Input) map[string][]string {
	meta := filepath.Join(in.Scratch, "esbuild-meta.json")
	argv := slices.Concat([]string{"npx", "--no-install", "esbuild"}, tests, []string{"--bundle", "--platform=node", "--format=esm",
		"--packages=external", "--log-level=silent", "--outdir=" + filepath.Join(in.Scratch, "esbuild"), "--metafile=" + meta})
	if _, err := in.Run(argv); err != nil {
		return nil
	}
	var m struct {
		Outputs map[string]struct {
			EntryPoint string
			Inputs     map[string]any
		}
	}
	raw, err := in.Read(meta)
	if err != nil || json.Unmarshal(raw, &m) != nil {
		return nil
	}
	deps := map[string][]string{}
	for _, o := range m.Outputs {
		for f := range o.Inputs {
			deps[o.EntryPoint] = append(deps[o.EntryPoint], f)
		}
	}
	return deps
}

var urlLiteral = regexp.MustCompile("new URL\\(\\s*[\"'`](\\.\\.?/[^\"'`$]*)[\"'`]\\s*,\\s*import\\.meta\\.url")

// withNamed adds to deps what the sources name by new URL("../x",
// import.meta.url), which a test reads or imports through a variable and no
// import graph shows; a source named so is analysed for its imports too.
func withNamed(tests []string, deps map[string][]string, in Input) map[string][]string {
	queue := slices.Clone(tests)
	for _, d := range deps {
		queue = append(queue, d...)
	}
	if deps == nil {
		deps = map[string][]string{}
	}
	seen := map[string]bool{}
	for len(queue) > 0 {
		var found []string
		for _, f := range queue {
			if seen[f] || !jsFile.MatchString(f) {
				continue
			}
			seen[f] = true
			raw, err := in.Read(f)
			if err != nil {
				continue
			}
			for _, m := range urlLiteral.FindAllSubmatch(raw, -1) {
				if named := path.Join(path.Dir(f), string(m[1])); slices.Contains(in.Files, named) {
					deps[f] = append(deps[f], named)
					if !seen[named] && jsFile.MatchString(named) {
						found = append(found, named)
					}
				}
			}
		}
		slices.Sort(found)
		queue = slices.Compact(found)
		if len(queue) == 0 {
			break
		}
		for entry, d := range graph(queue, in) {
			deps[entry] = append(deps[entry], d...)
			queue = append(queue, d...)
		}
	}
	return deps
}

var excluded = regexp.MustCompile(`-e\s+([^\s)|]+)`)

// node runs the related tests with the command's own runner, one process per
// CPU of the session's share.
func (c command) node(in Input) []string {
	tests := matching(in.Files, nodeTest)
	flags, pos := c.split()
	// What the project's own listing filters out stays out.
	for _, p := range pos {
		if listing(p) && strings.Contains(p, "grep -v") {
			for _, m := range excluded.FindAllStringSubmatch(p, -1) {
				tests = slices.DeleteFunc(tests, func(t string) bool { return strings.Contains("/"+t, strings.Trim(m[1], `"'`)) })
			}
		}
	}
	if len(tests) == 0 {
		return nil
	}
	sel := selected(tests, in.Changed, nil)
	if slices.ContainsFunc(in.Changed, func(f string) bool { return !slices.Contains(tests, f) }) {
		sel = selected(tests, in.Changed, withNamed(tests, graph(tests, in), in))
	}
	if len(sel) == 0 {
		return nil
	}
	out := slices.Clone(c.prefix)
	if in.Share != "" {
		out = append(out, "--test-concurrency="+in.Share)
	}
	for i := 0; i < len(flags); i++ {
		switch {
		case flags[i] == "--test-concurrency":
			i++
		case !strings.HasPrefix(flags[i], "--test-concurrency="):
			out = append(out, flags[i])
		}
	}
	return append(out, sel...)
}

// script reads what "npm test" runs and selects with that runner.
func (c command) script(in Input) []string {
	var pkg struct {
		Scripts map[string]string
		Dev     map[string]string `json:"devDependencies"`
	}
	raw, err := in.Read("package.json")
	if err != nil || json.Unmarshal(raw, &pkg) != nil {
		return nil
	}
	test := pkg.Scripts["test"]
	switch {
	case strings.Contains(test, "vitest"):
		return js([]string{"npx"}, []string{"vitest", "related", "--run", "--passWithNoTests"}, in)
	case strings.Contains(test, "jest"):
		return js([]string{"npx"}, []string{"jest", "--passWithNoTests", "--findRelatedTests"}, in)
	case strings.Contains(test, "tsx") || pkg.Dev["tsx"] != "":
		return command{kind: "node", prefix: []string{"npx", "tsx", "--test"}}.node(in)
	case strings.Contains(test, "node --test"):
		return command{kind: "node", prefix: []string{"node", "--test"}}.node(in)
	}
	return nil
}
