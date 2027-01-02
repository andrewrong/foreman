package suite

import (
	"encoding/json"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/BurntSushi/toml"
)

var (
	parallelEnv = regexp.MustCompile(`^((?:GOMAXPROCS|CARGO_BUILD_JOBS|RUST_TEST_THREADS|NEXTEST_TEST_THREADS|PYTEST_XDIST_AUTO_NUM_WORKERS|FOREMAN_CPU_SHARE)=)(\d+)$`)
	// A script's words with the operators that end a command.
	scriptWord = regexp.MustCompile(`&&|\|\||[;|&\n]|[^\s;|&]+|[ \t\r]+`)
)

// parallelFlags are the flags by which a runner's command line sets how much
// runs at once.
func parallelFlags(kind string) []string {
	switch kind {
	case "go":
		return []string{"-p", "-parallel", "-test.parallel"}
	case "cargo":
		return []string{"-j", "--jobs", "--build-jobs", "--test-threads"}
	case "pytest":
		return []string{"-n", "--numprocesses"}
	}
	return nil
}

// Cap is argv with every parallelism a test command sets above the
// FOREMAN_CPU_SHARE of env lowered to it (D-735). A node test runner named in
// argv that sets none gets --test-concurrency after --test, as node has no
// variable for it; what else argv does not set comes from env itself. argv is
// not changed.
func Cap(argv, env []string) []string {
	share := 0
	for _, kv := range env {
		if v, ok := strings.CutPrefix(kv, "FOREMAN_CPU_SHARE="); ok {
			share, _ = strconv.Atoi(v)
		}
	}
	if share < 1 {
		return argv
	}
	out := slices.Clone(argv)
	s, ok := script(argv)
	if !ok {
		if at, flag := capWords(out, share); flag != "" {
			out = slices.Insert(out, at+1, flag)
		}
		return out
	}
	tokens := scriptWord.FindAllString(s, -1)
	var words []string
	var at []int
	for i := 0; i <= len(tokens); i++ {
		if i < len(tokens) && !strings.ContainsAny(tokens[i][:1], ";|&\n") {
			if strings.TrimSpace(tokens[i]) != "" {
				words, at = append(words, tokens[i]), append(at, i)
			}
			continue
		}
		if n, flag := capWords(words, share); flag != "" {
			words[n] += " " + flag
		}
		for j, w := range words {
			tokens[at[j]] = w
		}
		words, at = words[:0], at[:0]
	}
	// Quotes and redirections are not tokens of their own, so all of s is kept.
	out[2] = strings.Join(tokens, "")
	return out
}

// capWords lowers what one command's words set above share, in place. add is
// the flag the command lacks, to go after words[at].
func capWords(words []string, share int) (at int, add string) {
	limit := strconv.Itoa(share)
	lower := func(n string) (string, bool) {
		v, err := strconv.Atoi(n)
		return limit, err == nil && v > share
	}
	for i, w := range words {
		if m := parallelEnv.FindStringSubmatch(w); m != nil {
			if v, ok := lower(m[2]); ok {
				words[i] = m[1] + v
			}
		}
	}
	c, ok := recognise(words)
	if !ok {
		return 0, ""
	}
	if c.kind == "node" {
		return capNode(words, slices.Index(words, "--test"), limit, lower) // prefix drops "exec"
	}
	for i := len(c.prefix); i < len(words); i++ {
		for _, flag := range parallelFlags(c.kind) {
			rest, found := strings.CutPrefix(words[i], flag)
			if !found {
				continue
			}
			if rest == "" && i+1 < len(words) {
				if v, ok := lower(words[i+1]); ok {
					words[i+1] = v
				}
				break
			}
			eq := ""
			if r, ok := strings.CutPrefix(rest, "="); ok {
				eq, rest = "=", r
			}
			if v, ok := lower(rest); ok {
				words[i] = flag + eq + v
			}
		}
	}
	return 0, ""
}

// capNode caps the node test runner whose --test is words[test].
func capNode(words []string, test int, limit string, lower func(string) (string, bool)) (int, string) {
	const flag = "--test-concurrency"
	found := false
	for i, w := range words {
		switch v, eq := strings.CutPrefix(w, flag+"="); {
		case eq:
			if v, ok := lower(v); ok {
				words[i] = flag + "=" + v
			}
		case w == flag && i+1 < len(words):
			if v, ok := lower(words[i+1]); ok {
				words[i+1] = v
			}
		default:
			continue
		}
		found = true
	}
	if found {
		return 0, ""
	}
	return test, flag + "=" + limit
}

var nodeScript = regexp.MustCompile(`(^|[\s;&|/])(node|tsx)(\s|$)`)

// NoteScriptNode sets an empty note to the command of argv that reaches node
// tests only through the package's test script, where Cap cannot reach them
// (D-735); a nil note wants none. A script that names vitest, jest or the share caps itself or is capped
// by the environment. read reads a file of argv's directory.
func NoteScriptNode(note *string, argv []string, read func(string) ([]byte, error)) {
	if note == nil || *note != "" {
		return
	}
	for _, p := range commands(argv) {
		c, ok := recognise(p.words)
		if !ok || c.kind != "script" || slices.Equal(p.words[len(p.words)-len(c.args)-2:][:2], []string{"bun", "test"}) {
			continue
		}
		var pkg struct{ Scripts map[string]string }
		raw, err := read("package.json")
		if err != nil || json.Unmarshal(raw, &pkg) != nil {
			continue
		}
		test := pkg.Scripts["test"]
		if nodeScript.MatchString(test) && !strings.Contains(test, "vitest") && !strings.Contains(test, "jest") && !strings.Contains(test, "FOREMAN_CPU_SHARE") {
			*note = strings.Join(c.prefix, " ")
			return
		}
	}
}

// CargoEnv is env without the parallelism variables that would raise a lower
// limit the project's own cargo or nextest config sets for a command run in
// dir (D-735): a variable beats the config. The nearest file that names a limit
// decides, as for cargo; CARGO_HOME's comes last. A negative build.jobs counts
// as lower: it depends on the machine. A command that changes directory or
// passes --config is read as one that does not.
func CargoEnv(env []string, dir string, read func(string) ([]byte, error)) []string {
	var files []string
	for d := dir; ; d = path.Dir(d) {
		files = append(files, path.Join(d, ".cargo/config"), path.Join(d, ".cargo/config.toml"), path.Join(d, ".config/nextest.toml"))
		if d == path.Dir(d) {
			break
		}
	}
	for _, kv := range env {
		if home, ok := strings.CutPrefix(kv, "CARGO_HOME="); ok {
			files = append(files, path.Join(home, "config"), path.Join(home, "config.toml"))
		}
	}
	limits := map[string]int{}
	set := func(name string, v any) {
		if t, ok := v.(map[string]any); ok {
			v = t["value"]
		}
		n, err := strconv.Atoi(fmt.Sprint(v))
		if _, named := limits[name]; err == nil && !named {
			limits[name] = n
		}
	}
	for _, f := range files {
		var c struct {
			Build   map[string]any
			Env     map[string]any
			Profile map[string]map[string]any
		}
		raw, err := read(f)
		if err != nil || toml.Unmarshal(raw, &c) != nil {
			continue
		}
		set("CARGO_BUILD_JOBS", c.Build["jobs"])
		set("RUST_TEST_THREADS", c.Env["RUST_TEST_THREADS"])
		set("NEXTEST_TEST_THREADS", c.Env["NEXTEST_TEST_THREADS"])
		for _, p := range c.Profile {
			if n, err := strconv.Atoi(fmt.Sprint(p["test-threads"])); err == nil {
				if old, named := limits["NEXTEST_TEST_THREADS"]; !named || n < old {
					limits["NEXTEST_TEST_THREADS"] = n
				}
			}
		}
	}
	return slices.DeleteFunc(slices.Clone(env), func(kv string) bool {
		name, v, _ := strings.Cut(kv, "=")
		limit, named := limits[name]
		have, err := strconv.Atoi(v)
		return named && err == nil && limit < have
	})
}
