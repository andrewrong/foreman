// Package cikit is the CI coverage kit (D-192): it reads, never runs, the CI
// workflow files of a project's default branch, lists the jobs and steps CI
// runs, compares them with the project's [[ci]] rows and tells the owner what
// local L0 does not cover.
package cikit

import (
	"fmt"
	"path"
	"sort"
	"strings"

	"go.yaml.in/yaml/v3"
)

// Job is one CI job of a workflow file. A matrix is one job; a job that calls
// a reusable workflow is one job without steps (Reusable), never expanded.
type Job struct {
	File     string // base name of the workflow file, e.g. "ci.yml"
	Workflow string // the workflow's name: (the file name when it has none)
	ID       string // job id
	Name     string // display name (the id when none)
	Reusable bool   // the job is a `uses:` call of a reusable workflow
	Steps    []Step // the steps that matter (checkout, setup, cache and upload are left out)
	Notes    []string
}

// Step is one step that runs something.
type Step struct {
	Index     int    // 1-based position among all steps of the job
	Name, ID  string // either may be empty
	Run, Uses string
	Candidate []string // a candidate l0 argv; nil when none is safe to suggest
	Notes     []string
}

// Label is the step's name for messages.
func (s Step) Label() string {
	switch {
	case s.Name != "":
		return s.Name
	case s.ID != "":
		return s.ID
	}
	return fmt.Sprintf("#%d", s.Index)
}

// Key is the stable identity of a job: file and job id.
func (j Job) Key() string { return j.File + "#" + j.ID }

type wfDoc struct {
	Name string    `yaml:"name"`
	On   yaml.Node `yaml:"on"`
	True yaml.Node `yaml:"true"` // YAML 1.1 readers turn the key "on" into true
	Jobs yaml.Node `yaml:"jobs"`
}

type jobDoc struct {
	Name      string    `yaml:"name"`
	If        string    `yaml:"if"`
	Uses      string    `yaml:"uses"`
	Services  yaml.Node `yaml:"services"`
	Container yaml.Node `yaml:"container"`
	Env       yaml.Node `yaml:"env"`
	Steps     []stepDoc `yaml:"steps"`
}

type stepDoc struct {
	Name string    `yaml:"name"`
	ID   string    `yaml:"id"`
	If   string    `yaml:"if"`
	Uses string    `yaml:"uses"`
	Run  string    `yaml:"run"`
	Env  yaml.Node `yaml:"env"`
	With yaml.Node `yaml:"with"`
}

// Parse reads the jobs of one workflow file. Path filters and `if` are only
// noted on the job, never evaluated.
func Parse(file string, data []byte) ([]Job, error) {
	var d wfDoc
	if err := yaml.Unmarshal(data, &d); err != nil {
		return nil, fmt.Errorf("%s: %w", file, err)
	}
	base := path.Base(file)
	wf := d.Name
	if wf == "" {
		wf = base
	}
	var wfNotes []string
	for _, on := range []*yaml.Node{&d.On, &d.True} {
		if hasKey(on, "paths") || hasKey(on, "paths-ignore") {
			wfNotes = append(wfNotes, "workflow has a path filter (not evaluated)")
			break
		}
	}
	if d.Jobs.Kind != yaml.MappingNode {
		return nil, fmt.Errorf("%s: no jobs", file)
	}
	var jobs []Job
	for i := 0; i+1 < len(d.Jobs.Content); i += 2 {
		id := d.Jobs.Content[i].Value
		var jd jobDoc
		if err := d.Jobs.Content[i+1].Decode(&jd); err != nil {
			return nil, fmt.Errorf("%s: job %s: %w", file, id, err)
		}
		j := Job{File: base, Workflow: wf, ID: id, Name: jd.Name, Reusable: jd.Uses != "", Notes: append([]string(nil), wfNotes...)}
		if j.Name == "" {
			j.Name = id
		}
		if jd.If != "" {
			j.Notes = append(j.Notes, "job has if: "+jd.If+" (not evaluated)")
		}
		jobSafe := jd.Services.IsZero() && jd.Container.IsZero() && !mentions(&jd.Env, "secrets.")
		for n, sd := range jd.Steps {
			if ignoredUses(sd.Uses) {
				continue
			}
			st := Step{Index: n + 1, Name: sd.Name, ID: sd.ID, Run: sd.Run, Uses: sd.Uses}
			if sd.If != "" {
				st.Notes = append(st.Notes, "step has if: "+sd.If+" (not evaluated)")
			}
			if jobSafe && !mentions(&sd.Env, "secrets.") && !mentions(&sd.With, "secrets.") {
				st.Candidate = candidate(sd.Run)
			}
			j.Steps = append(j.Steps, st)
		}
		jobs = append(jobs, j)
	}
	return jobs, nil
}

// ParseAll reads every .yml/.yaml file; the files map is name to content. The
// first error is returned with the jobs of the files that did parse, so a
// broken file never hides the rest.
func ParseAll(files map[string]string) ([]Job, error) {
	names := make([]string, 0, len(files))
	for n := range files {
		if e := strings.ToLower(path.Ext(n)); e == ".yml" || e == ".yaml" {
			names = append(names, n)
		}
	}
	sort.Strings(names)
	var jobs []Job
	var firstErr error
	for _, n := range names {
		js, err := Parse(n, []byte(files[n]))
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		jobs = append(jobs, js...)
	}
	return jobs, firstErr
}

// ignoredUses: steps that prepare the runner and check nothing (D-192).
func ignoredUses(uses string) bool {
	if uses == "" {
		return false
	}
	name := strings.SplitN(uses, "@", 2)[0]
	repo := path.Base(name)
	switch {
	case name == "actions/checkout", name == "actions/cache", name == "actions/upload-artifact", name == "actions/download-artifact":
		return true
	case strings.HasPrefix(repo, "setup-"), repo == "mise-action", repo == "cache":
		return true
	}
	return false
}

// candidate returns the argv of a run that is one plain command: no shell
// syntax, no `${{ }}`, no network or service tool. Anything else gets none.
func candidate(run string) []string {
	run = strings.TrimSpace(run)
	if run == "" || strings.ContainsAny(run, "\n|&;<>$()`'\"\\*{}") {
		return nil
	}
	argv := strings.Fields(run)
	switch path.Base(argv[0]) {
	case "curl", "wget", "docker", "docker-compose", "ssh", "scp", "rsync", "psql", "gh", "sudo", "apt", "apt-get", "brew", "pip", "npx":
		return nil
	}
	if len(argv) > 1 && argv[0] == "git" && (argv[1] == "push" || argv[1] == "fetch" || argv[1] == "pull" || argv[1] == "clone") {
		return nil
	}
	return argv
}

func hasKey(n *yaml.Node, key string) bool {
	if n == nil {
		return false
	}
	if n.Kind == yaml.MappingNode {
		for i := 0; i+1 < len(n.Content); i += 2 {
			if n.Content[i].Value == key {
				return true
			}
		}
	}
	for _, c := range n.Content {
		if hasKey(c, key) {
			return true
		}
	}
	return false
}

// mentions reports whether any scalar under n contains sub.
func mentions(n *yaml.Node, sub string) bool {
	if n == nil {
		return false
	}
	if n.Kind == yaml.ScalarNode && strings.Contains(n.Value, sub) {
		return true
	}
	for _, c := range n.Content {
		if mentions(c, sub) {
			return true
		}
	}
	return false
}
