package suite

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// NodeCap is preloaded into every node process of a sandbox through
// NODE_OPTIONS, which refuses --test-concurrency itself (D-735). A test runner
// started without that flag, or with more than FOREMAN_CPU_SHARE, is started
// again with the share; this reaches runners behind npm scripts too. Node
// before 20.10 has no such flag and is left alone.
const NodeCap = `'use strict';
(() => {
  const share = parseInt(process.env.FOREMAN_CPU_SHARE, 10);
  const [major, minor] = process.versions.node.split('.').map(Number);
  if (!(share >= 1) || major < 20 || (major === 20 && minor < 10)) return;
  if (!process.execArgv.includes('--test') || process.env.NODE_TEST_CONTEXT || !require('node:worker_threads').isMainThread) return;
  const flags = [];
  let set = 0;
  for (let i = 0; i < process.execArgv.length; i++) {
    const m = /^--test[-_]concurrency(?:=(.*))?$/.exec(process.execArgv[i]);
    if (!m) flags.push(process.execArgv[i]);
    else set = Number(m[1] === undefined ? process.execArgv[++i] : m[1]);
  }
  if (set >= 1 && set <= share) return;
  const child = require('node:child_process').spawnSync(process.execPath,
    [...flags, '--test-concurrency=' + share, ...process.argv.slice(1)], { stdio: 'inherit' });
  if (child.signal) process.kill(process.pid, child.signal);
  process.exit(child.status === null ? 1 : child.status);
})();
`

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
// FOREMAN_CPU_SHARE of env lowered to it (D-735). What argv does not set comes
// from env itself. argv is not changed.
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
		capWords(out, share)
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
		capWords(words, share)
		for j, w := range words {
			tokens[at[j]] = w
		}
		words, at = words[:0], at[:0]
	}
	// Quotes and redirections are not tokens of their own, so all of s is kept.
	out[2] = strings.Join(tokens, "")
	return out
}

// capWords lowers what one command's words set above share, in place.
func capWords(words []string, share int) {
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
		return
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
}
