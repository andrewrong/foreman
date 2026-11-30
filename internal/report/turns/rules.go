package turns

import (
	"regexp"
	"strings"
)

// rule maps a command segment (or any text) to a class; the first rule of a
// table that matches decides.
type rule struct {
	class Class
	re    *regexp.Regexp
}

// metaCommand matches a command line that touches foreman's own files; it is
// tried on the whole line first, because a `;` inside a quoted script would
// split the file name from the command (a grep of the CI workflow is
// housekeeping even though it is a grep).
var metaCommand = regexp.MustCompile(`FOREMAN_|result-check|result\.json|\.github/|scripts/contracts|body_must_match|body_append|pull_request\.body|PR_BODY|Contracts:|runtime\.toml|roles\.toml|notify\.toml|projects/[^ /]+\.toml|foreman\.toml`)

// segmentRules are tried on each segment of a Bash command line, in order:
// work that looks like environment work (`npm test`, `uv run`), then
// environment, then context-hunting. A segment that matches nothing here is
// work.
var (
	workEnvRe = regexp.MustCompile(`^(npm|pnpm|yarn)\s+(run\s+)?(test|lint|build|check|typecheck|format|dev)\b|^(uv|poetry)\s+run\b|^npx\b`)
	envRe     = regexp.MustCompile(`^(which|type|whereis|hash|env|printenv)\b|^command\s+-v\b|\s(--version|-version)\b|^(node|python3?|ruby|go|java|cargo|rustc)\s+-[vV]\b|^go\s+(version|env|install|get|mod\s+(download|tidy))\b|^(uv|pip3?|pipx|brew|apt(-get)?|mise|asdf|nvm|rustup|corepack|conda|poetry)\b|^(npm|pnpm|yarn)\s+(install|i|ci|add|config|-v)\b|^(curl|wget|ping|nslookup|dig|ssh)\b`)
	contextRe = regexp.MustCompile(`^git\s+(-C\s+\S+\s+)?(diff|log|branch|merge-base|show|rev-parse|rev-list|ls-tree|ls-files|blame|status|remote|fetch|describe|cat-file|grep|name-rev|reflog|tag)\b|^(rg|ag|find|tree|fd)\b|^(grep|egrep|fgrep)\s(.*\s)?(-[A-Za-z]*[rR]|--recursive|--include)|^ls\s+-[A-Za-z]*R`)
)

func segmentRules() []rule {
	return []rule{{Work, workEnvRe}, {Env, envRe}, {Context, contextRe}}
}

// readCommand matches commands that read files named on their line; whether
// that is work depends on the files (pathWork).
var readCommand = regexp.MustCompile(`^(cat|sed|nl|head|tail|less|bat|ls|wc|grep|egrep|fgrep|stat|file)\b`)

// neutral segments say nothing about what the call was for.
var neutral = regexp.MustCompile(`^(cd|echo|export|set|true|printf|exit|:)\b`)

// pipeFilter segments only shape the output of the segment before them.
var pipeFilter = regexp.MustCompile(`^(head|tail|wc|sort|uniq|tr|cut|awk|xargs|tee)\b`)

var segmentSplit = regexp.MustCompile(`&&|\|\||;|\||\n`)

// sandboxError is what a refusal by the sandbox or the permissions looks like
// in a failed tool result.
var sandboxError = regexp.MustCompile(`(?i)permission denied|operation not permitted|sandbox|read-only file system|requires approval|not allowed|EACCES|blocked by`)

// metaPath matches files that belong to foreman's bookkeeping.
var metaPath = regexp.MustCompile(`result\.json|result-check|\.github/|scripts/contracts|runtime\.toml|roles\.toml|notify\.toml`)

var pathToken = regexp.MustCompile(`[A-Za-z0-9_./~+@-]*[A-Za-z0-9_]\.[A-Za-z0-9]{1,6}\b|[A-Za-z0-9_.~+@-]+(?:/[A-Za-z0-9_.~+@-]+)+`)

// Options tells the classifier what the Run was given.
type Options struct {
	// Context is the text of the Run's context.md (kept since D-162); files
	// named in it are the files of the step or diff. Empty when not kept.
	Context string
	// StrictReads makes reading a file that context.md does not name
	// context-hunting; set for reviewers, whose package holds the diff. Without
	// Context it has no effect: nothing says what was in the diff.
	StrictReads bool
}

type classifier struct {
	opt      Options
	ctxPaths map[string]bool
	failed   map[string]bool // commands that failed and were not followed by an edit
	resultW  bool            // result.json was written once already
}

func newClassifier(opt Options) *classifier {
	c := &classifier{opt: opt, ctxPaths: map[string]bool{}, failed: map[string]bool{}}
	for _, p := range pathToken.FindAllString(opt.Context, -1) {
		c.ctxPaths[strings.TrimPrefix(p, "./")] = true
	}
	return c
}

// classify labels the calls of a Run in order: retries and sandbox refusals
// depend on what came before.
func (c *classifier) classify(p *parsed) {
	for _, t := range p.turns {
		for _, cl := range t.calls {
			cl.class = c.callClass(cl)
			key := callKey(cl)
			if cl.failed {
				c.failed[key] = true
			}
			if isEdit(cl.name) {
				clear(c.failed)
			}
		}
	}
}

func isEdit(name string) bool {
	return name == "Edit" || name == "Write" || name == "MultiEdit" || name == "NotebookEdit"
}

func callKey(cl *call) string {
	if cmd, ok := cl.input["command"].(string); ok {
		return "bash " + strings.Join(strings.Fields(cmd), " ")
	}
	return cl.name + " " + str(cl.input["file_path"]) + str(cl.input["path"]) + str(cl.input["pattern"])
}

func str(v any) string {
	s, _ := v.(string)
	return s
}

func (c *classifier) callClass(cl *call) Class {
	if c.failed[callKey(cl)] { // the same command again, nothing changed in between
		return Meta
	}
	if cl.failed && sandboxError.MatchString(cl.result) {
		return Meta
	}
	switch cl.name {
	case "Bash":
		return c.bashClass(str(cl.input["command"]))
	case "Read":
		return c.readClass(str(cl.input["file_path"]))
	case "Edit", "MultiEdit", "NotebookEdit":
		if metaPath.MatchString(str(cl.input["file_path"])) {
			return Meta
		}
		return Work
	case "Write": // the first result.json is the verdict itself, work
		p := str(cl.input["file_path"])
		if strings.HasSuffix(p, "result.json") && !c.resultW {
			c.resultW = true
			return Work
		}
		if metaPath.MatchString(p) {
			return Meta
		}
		return Work
	case "Glob":
		return Context
	case "Grep":
		if p := str(cl.input["path"]); p != "" {
			return c.readClass(p)
		}
		return Context
	case "WebFetch", "WebSearch":
		return Env
	case "Task", "Agent":
		return Context
	}
	return Work
}

// bashClass is Meta for a command line on foreman's files, else the class of
// the first segment that says something.
func (c *classifier) bashClass(cmd string) Class {
	if metaCommand.MatchString(cmd) {
		return Meta
	}
	for i, seg := range segmentSplit.Split(cmd, -1) {
		seg = strings.TrimSpace(seg)
		if seg == "" || neutral.MatchString(seg) || (i > 0 && pipeFilter.MatchString(seg)) {
			continue
		}
		for _, r := range segmentRules() {
			if r.re.MatchString(seg) {
				return r.class
			}
		}
		if readCommand.MatchString(seg) {
			return c.pathsClass(pathToken.FindAllString(seg, -1))
		}
		return Work
	}
	return Work
}

func (c *classifier) readClass(path string) Class {
	if metaPath.MatchString(path) {
		return Meta
	}
	return c.pathsClass([]string{path})
}

// pathsClass is work when any file is named in context.md, or when the
// classifier cannot tell (reads are only hunting in strict mode).
func (c *classifier) pathsClass(paths []string) Class {
	if !c.opt.StrictReads || c.opt.Context == "" || len(paths) == 0 {
		return Work
	}
	for _, p := range paths {
		p = strings.TrimPrefix(p, "./")
		for known := range c.ctxPaths {
			if p == known || strings.HasSuffix(p, "/"+known) || (strings.Contains(p, "/") && strings.HasSuffix(known, "/"+p)) {
				return Work
			}
		}
	}
	return Context
}
