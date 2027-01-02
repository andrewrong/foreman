package suite

import (
	"cmp"
	"encoding/json"
	"fmt"
	"maps"
	"path"
	"slices"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

// CI is what the default branch's workflows prove (D-732): the test commands a
// pull request is sure to run, each with the job that must succeed.
type CI struct{ steps []ciStep }

// Left is what one plan left to CI: the jobs that must succeed on the head, and
// why a whole suite it kept is not proven.
type Left struct{ Jobs, Unproven []string }

type ciStep struct {
	dir, job, file string
	cmd            command
	paths          []string // the pull_request path filter; nil: none
	why            string   // why it proves nothing; "": it does
	run            string
	declared       [][]string // the commands a [[ci]] row calls this step; cmd is then unset
}

type wfDefaults struct {
	Run struct {
		Shell string `yaml:"shell"`
		Dir   string `yaml:"working-directory"`
	} `yaml:"run"`
}

type wfFile struct {
	Name     string           `yaml:"name"`
	On       any              `yaml:"on"`
	Env      map[string]any   `yaml:"env"`
	Defaults wfDefaults       `yaml:"defaults"`
	Jobs     map[string]wfJob `yaml:"jobs"`
}

type wfJob struct {
	Name     string         `yaml:"name"`
	If       any            `yaml:"if"`
	Continue any            `yaml:"continue-on-error"`
	Strategy map[string]any `yaml:"strategy"`
	Uses     string         `yaml:"uses"`
	Needs    any            `yaml:"needs"`
	Env      map[string]any `yaml:"env"`
	Defaults wfDefaults     `yaml:"defaults"`
	Steps    []struct {
		Name     string         `yaml:"name"`
		ID       string         `yaml:"id"`
		If       any            `yaml:"if"`
		Continue any            `yaml:"continue-on-error"`
		Run      string         `yaml:"run"`
		Shell    string         `yaml:"shell"`
		Dir      string         `yaml:"working-directory"`
		Env      map[string]any `yaml:"env"`
		Uses     string         `yaml:"uses"`
		With     map[string]any `yaml:"with"`
	} `yaml:"steps"`
}

// words is a YAML scalar or list of strings.
func words(v any) []string {
	switch x := v.(type) {
	case string:
		return []string{x}
	case []any:
		var out []string
		for _, e := range x {
			out = append(out, fmt.Sprint(e))
		}
		return out
	}
	return nil
}

// trigger reads the workflow's pull_request trigger.
func trigger(on any) (paths []string, why string) {
	m, isMap := on.(map[string]any)
	if !isMap {
		if slices.Contains(words(on), "pull_request") {
			return nil, ""
		}
		return nil, "没有 pull_request 触发"
	}
	pr, ok := m["pull_request"]
	if !ok {
		return nil, "没有 pull_request 触发"
	}
	filters, _ := pr.(map[string]any)
	for k, v := range filters {
		if k != "paths" {
			return nil, "pull_request 带 " + k + " 过滤"
		}
		paths = words(v)
		if len(paths) == 0 || slices.ContainsFunc(paths, func(p string) bool { return strings.HasPrefix(p, "!") }) {
			return nil, "paths 过滤为空或含排除项"
		}
	}
	return paths, ""
}

func narrowsEnv(name string) bool {
	return slices.Contains([]string{"GOFLAGS", "PYTEST_ADDOPTS", "NODE_OPTIONS"}, name)
}

// narrowing reports a flag that makes a whole-suite command skip tests.
func (c command) narrowing() bool {
	flags, _ := c.split()
	return has(flags, "-short", "-skip", "--skip", "--lib", "--bins", "--doc", "--no-run", "--ignore", "--ignore-glob", "--deselect", "-m", "-k",
		"--collect-only", "--co", "--lf", "--last-failed", "--sw", "--stepwise", "--exclude", "--shard", "--test-shard", "--test-only",
		"--test-skip-pattern", "--test-name-pattern", "--changed", "--changedSince", "--onlyChanged", "-o", "--project",
		"--testPathIgnorePatterns", "--testPathPatterns", "-t", "--testNamePattern")
}

// flow are the shell words after which a script no longer says what runs.
func flow(w string) bool {
	return strings.Contains(w, "()") || slices.Contains([]string{"if", "then", "else", "elif", "fi", "for", "while", "until", "do", "done", "case", "function", "{", "}", "exit", "trap", "return"}, w)
}

// runs reads the test commands of one run script, each with the directory it
// runs in; why says the script cannot be judged as a whole.
func runs(text, dir string) (found []ciStep, why string) {
	var lines []string
	for _, l := range strings.Split(text, "\n") {
		if !strings.HasPrefix(strings.TrimSpace(l), "#") {
			lines = append(lines, l)
		}
	}
	text = strings.Join(lines, "\n")
	unclear := "脚本结构无法判定"
	if strings.Contains(text, "<<") {
		why = unclear
	}
	before := ""
	for _, p := range parts(text) {
		piped := p.op == "|" || before == "|"
		before = p.op
		if len(p.words) == 0 {
			continue
		}
		switch w := p.words[0]; {
		case p.op == "||" || p.op == "&" || flow(w):
			why = unclear
		case w == "set" && slices.ContainsFunc(p.words, func(a string) bool { return strings.HasPrefix(a, "+") }):
			why = unclear
		case w == "cd":
			if len(p.words) != 2 || strings.ContainsAny(p.words[1], "$~\"'`") || path.IsAbs(p.words[1]) || p.words[1] == "-" {
				why = unclear
			} else {
				dir = path.Join(dir, p.words[1])
			}
		}
		c, ok := recognise(p.words)
		if !ok {
			continue
		}
		st := ciStep{dir: dir, cmd: c}
		switch {
		case piped:
			st.why = "测试命令在管道里"
		case slices.ContainsFunc(c.args, func(a string) bool { return strings.Contains(a, "$") && !listing(a) }):
			st.why = "命令参数含变量"
		case slices.ContainsFunc(c.prefix, func(w string) bool { name, _, set := strings.Cut(w, "="); return set && narrowsEnv(name) }):
			st.why = "环境变量可能缩小测试范围"
		case c.narrowing():
			st.why = "命令带缩小范围的参数"
		}
		found = append(found, st)
	}
	return found, why
}

// reject is why job id of f proves nothing, whatever its steps say.
func (f wfFile) reject(job wfJob) string {
	switch {
	case job.If != nil:
		return "job 带 if 条件"
	case job.Continue != nil:
		return "job 带 continue-on-error"
	case job.Strategy["matrix"] != nil:
		return "job 用了 matrix"
	case job.Uses != "":
		return "job 调用可复用 workflow"
	}
	seen := map[string]bool{}
	for queue := words(job.Needs); len(queue) > 0; queue = queue[1:] {
		need := f.Jobs[queue[0]]
		if need.If != nil {
			return "依赖的 job 带 if 条件"
		}
		if !seen[queue[0]] {
			seen[queue[0]], queue = true, append(queue, words(need.Needs)...)
		}
	}
	return ""
}

// Row is a [[ci]] row declaring one workflow step equivalent to commands.
type Row struct {
	Workflow, Job, Step string
	Argv                [][]string
}

// Versions reads a file before and after the change; "" when absent.
type Versions func(path string) (before, after string)

// Prove reads the workflow files of the default branch, by path.
func Prove(workflows map[string]string, rows ...Row) (p CI) {
	files := map[string]wfFile{}
	names := map[string]int{} // how many jobs report a check run of this name
	for file, text := range workflows {
		var f wfFile
		if yaml.Unmarshal([]byte(text), &f) != nil {
			continue
		}
		files[file] = f
		for id, job := range f.Jobs {
			names[cmp.Or(job.Name, id)]++
		}
	}
	for _, file := range slices.Sorted(maps.Keys(files)) {
		f := files[file]
		paths, whyOn := trigger(f.On)
		for _, id := range slices.Sorted(maps.Keys(f.Jobs)) {
			job := f.Jobs[id]
			name := cmp.Or(job.Name, id)
			why := cmp.Or(whyOn, f.reject(job), ambiguous(name, file, files, names))
			for _, st := range f.steps(job, why, declared(f, job, path.Base(file), id, rows)) {
				st.job, st.file, st.paths = name, path.Base(file), paths
				p.steps = append(p.steps, st)
			}
		}
	}
	return p
}

// declared maps the index of each step of the job a row names, and names only
// once, to the commands it declares.
func declared(f wfFile, job wfJob, file, id string, rows []Row) map[int][][]string {
	out := map[int][][]string{}
	for _, r := range rows {
		if r.Workflow != file || r.Job != id || r.Step == "" {
			continue
		}
		var at []int
		for i, s := range job.Steps {
			if r.Step == s.Name || r.Step == s.ID || r.Step == "#"+strconv.Itoa(i+1) {
				at = append(at, i)
			}
		}
		if len(at) == 1 {
			out[at[0]] = append(out[at[0]], r.Argv...)
		}
	}
	return out
}

// ambiguous is why a check run called name would not tell this job from others.
func ambiguous(name, file string, files map[string]wfFile, names map[string]int) string {
	switch {
	case strings.Contains(name, "${{"):
		return "job 名含表达式"
	case names[name] > 1:
		return "job 名 " + name + " 不唯一"
	}
	for other, o := range files {
		if other != file && o.Name == name {
			return "job 名与另一个 workflow 同名"
		}
	}
	return ""
}

// steps are the test commands of job; why already says the job proves nothing.
func (f wfFile) steps(job wfJob, why string, rows map[int][][]string) (out []ciStep) {
	for i, s := range job.Steps {
		if strings.HasPrefix(s.Uses, "actions/checkout@") && (s.With["ref"] != nil || s.With["repository"] != nil || s.With["sparse-checkout"] != nil) {
			why = cmp.Or(why, "checkout 的不是 PR 的完整代码")
		}
		dir := path.Clean(cmp.Or(s.Dir, job.Defaults.Run.Dir, f.Defaults.Run.Dir, "."))
		found, whyRun := runs(s.Run, dir)
		var env []string
		for _, m := range []map[string]any{f.Env, job.Env, s.Env} {
			env = slices.AppendSeq(env, maps.Keys(m))
		}
		shell := cmp.Or(s.Shell, job.Defaults.Run.Shell, f.Defaults.Run.Shell)
		step := ""
		switch {
		case s.If != nil:
			step = "步骤带 if 条件"
		case s.Continue != nil:
			step = "步骤带 continue-on-error"
		case shell != "" && shell != "bash" && shell != "sh":
			step = "步骤用了自定义 shell"
		case slices.ContainsFunc(env, narrowsEnv):
			step = "环境变量可能缩小测试范围"
		}
		if rows[i] != nil && s.Run != "" {
			if slices.ContainsFunc(parts(s.Run), func(p part) bool { return p.op == "|" }) {
				step = cmp.Or(step, "测试命令在管道里")
			}
			found = append(found, ciStep{dir: dir, declared: rows[i]})
		}
		for _, st := range found {
			st.why, st.run = cmp.Or(why, step, whyRun, st.why), s.Run
			out = append(out, st)
		}
	}
	return out
}

// selecting is what c's flags add to the tests a plain run of its kind covers.
func (c command) selecting() (out []string) {
	flags, _ := c.split()
	for i, f := range flags {
		name, value, _ := strings.Cut(f, "=")
		if (name == "-tags" || name == "--features") && value == "" && i+1 < len(flags) {
			value = flags[i+1]
		}
		switch name {
		case "-tags", "--features":
			out = append(out, name+"="+value)
		case "-race", "--all-features", "--all-targets":
			out = append(out, name)
		case "--workspace", "--all":
			out = append(out, "--workspace")
		}
	}
	if c.kind == "cargo" && !slices.Contains(c.prefix, "nextest") && !has(flags, "--all-targets") {
		out = append(out, "doc tests")
	}
	return out
}

// includes reports whether every test of local also runs in c.
func (c command) includes(local command) bool {
	wide := c.selecting()
	if slices.ContainsFunc(local.selecting(), func(s string) bool { return !slices.Contains(wide, s) }) {
		return false
	}
	_, pos := c.split()
	_, own := local.split()
	return len(pos) == 0 || len(own) > 0 && !slices.ContainsFunc(own, func(p string) bool { return !slices.Contains(pos, p) })
}

// skips reports a pull request on which the path filter keeps the job from
// starting; changed is repository-relative, nil when there is no pull request.
func skips(paths []string, dir string, changed []string) bool {
	if paths == nil || dir == "." || changed == nil {
		return false
	}
	return !slices.ContainsFunc(changed, func(f string) bool { return strings.HasPrefix(f, dir+"/") })
}

// packageScripts are the scripts of dir's package.json after the change; edited
// names them when the change alters them or they cannot be compared.
func packageScripts(dir string, changed []string, at Versions) (named map[string]string, edited string) {
	scripts := func(text string) (map[string]string, bool) {
		var pkg struct{ Scripts map[string]string }
		err := json.Unmarshal([]byte(text), &pkg)
		return pkg.Scripts, err == nil
	}
	file := path.Join(dir, "package.json")
	before, after := at(file)
	now, ok := scripts(after)
	if slices.Contains(changed, file) {
		if was, readable := scripts(before); !ok || !readable || !maps.Equal(was, now) {
			return now, file + " 的 scripts"
		}
	}
	return now, ""
}

// through is the file a run line goes through to the tests, and changed edits:
// a script it names, the Makefile, or the package.json whose scripts it runs.
func through(dir, run string, changed []string, at Versions) string {
	if len(changed) == 0 || at == nil {
		return ""
	}
	seen := map[string]bool{}
	for queue := []string{run}; len(queue) > 0; queue = queue[1:] {
		for _, p := range parts(queue[0]) {
			var named map[string]string
			if slices.ContainsFunc(p.words, func(w string) bool { return slices.Contains([]string{"npm", "pnpm", "yarn", "bun"}, w) }) {
				var edited string
				if named, edited = packageScripts(dir, changed, at); edited != "" {
					return edited
				}
			}
			for _, w := range p.words {
				if w == "make" {
					w = "Makefile"
				}
				if f := path.Join(dir, w); slices.Contains(changed, f) {
					return f
				}
				if named[w] != "" && !seen[w] {
					seen[w], queue = true, append(queue, named["pre"+w], named[w], named["post"+w])
				}
			}
		}
	}
	return ""
}

// prove is the job that runs local, the suite in argv, in dir, or why none is
// proven to.
func (p CI) prove(dir string, argv []string, local command, files, changed []string, at Versions) (job, why string) {
	why = "默认分支的 CI 里没有认得出的整套测试步骤"
	for _, s := range p.steps {
		declared := slices.ContainsFunc(s.declared, func(a []string) bool { return slices.Equal(a, argv) })
		if s.dir != dir || !declared && (s.declared != nil || s.cmd.kind != local.kind || !s.cmd.whole(files)) {
			continue
		}
		all := dir + "/**"
		switch {
		case s.why != "":
			why = s.file + "：" + s.why
		case s.paths != nil && !slices.Contains(s.paths, "**") && (dir == "." || !slices.Contains(s.paths, all)):
			why = s.file + "：paths 过滤不含整个语言根"
		case !declared && !s.cmd.includes(local):
			why = s.file + "：CI 的测试范围比本机命令窄"
		case skips(s.paths, dir, changed):
			why = s.file + "：本次改动不触发它的 paths 过滤"
		default:
			if f := through(s.dir, s.run, changed, at); f != "" {
				why = s.file + "：本次改动了 CI 步骤经过的 " + f
				continue
			}
			return s.job, ""
		}
	}
	return "", why
}

// Cover reports the CI jobs that run every whole suite of argv on a pull
// request changing changed: argv runs in dir, whose files are files. reason is
// set when a whole suite is not proven; both are empty without one.
func (p CI) Cover(dir string, argv, files, changed []string, at Versions) (jobs []string, reason string) {
	simple := true
	var suites []command
	var text []string
	_, isScript := script(argv)
	for _, part := range commands(argv) {
		if isScript && len(part.words) > 0 && (part.op == "||" || part.op == "&" || part.words[0] == "cd" || flow(part.words[0])) {
			simple = false
		}
		if c, ok := recognise(part.words); ok && c.whole(files) {
			suites, text = append(suites, c), append(text, strings.Join(part.words, " "))
		}
	}
	for i, c := range suites {
		job, why := p.prove(dir, argv, c, files, changed, at)
		if !simple {
			why = "本机命令结构无法安全拆分"
		}
		if why != "" {
			root := dir
			if root == "." {
				root = "仓库根"
			}
			return nil, fmt.Sprintf("%s 的整套测试 %q 无 CI 证明：%s", root, text[i], why)
		}
		jobs = append(jobs, job)
	}
	slices.Sort(jobs)
	return slices.Compact(jobs), ""
}

// declares are the words a test of the given name is declared with, and the
// files that can hold it.
func declares(name string, files []string) (needles, in []string) {
	switch last := name[strings.LastIndex(name, ":")+1:]; {
	case strings.Contains(name, "::"):
		return []string{"fn " + last + "("}, slices.DeleteFunc(slices.Clone(files), func(f string) bool { return !strings.HasSuffix(f, ".rs") })
	case (strings.HasPrefix(name, "Test") || strings.HasPrefix(name, "Fuzz") || strings.HasPrefix(name, "Example")) && !strings.Contains(name, " "):
		top, _, _ := strings.Cut(name, "/")
		return []string{"func " + top + "("}, slices.DeleteFunc(slices.Clone(files), func(f string) bool { return !strings.HasSuffix(f, "_test.go") })
	}
	return []string{"'" + name + "'", `"` + name + `"`, "`" + name + "`"}, matching(files, nodeTest)
}

// Forced lists the files holding the failing tests (D-732), so the next round's
// related tests include them; files are repository-relative.
func Forced(failing, files []string, read func(string) ([]byte, error)) (out []string) {
	for _, name := range failing {
		head, _, _ := strings.Cut(name, "::")
		if at := slices.IndexFunc(files, func(f string) bool { return head == f || strings.HasSuffix(head, "/"+f) }); at >= 0 {
			out = append(out, files[at])
			continue
		}
		needles, in := declares(name, files)
		for _, f := range in {
			raw, err := read(f)
			if err == nil && slices.ContainsFunc(needles, func(n string) bool { return strings.Contains(string(raw), n) }) {
				out = append(out, f)
			}
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}
