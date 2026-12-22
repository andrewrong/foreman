package lint

import (
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"

	"go.yaml.in/yaml/v3"
)

// Doc drift (D-143): the design files and the development plan name paths and
// decisions by hand; these checks find the ones that no longer exist or no
// longer hold. They read a Tree, so the same function serves the CI test (a
// directory walk) and the daily digest (a commit of the mirror).

// Tree is a read-only view of a repository state.
type Tree struct {
	Files []string                          // every tracked file, slash-separated, repository-relative
	Read  func(path string) (string, error) // content of one file
}

const (
	// PlanDoc is the development plan, compacted by a dev session (D-143).
	PlanDoc = "docs/dev/plan.md"
	// driftIgnore on a line exempts the paths cited on it (planned files,
	// examples that are not repository paths).
	driftIgnore = "docpath:ignore"
	designDir   = "spec/design/"
	modulesFile = "spec/design/modules.yaml"
	decisions   = "spec/" + decisionsFile
	archive     = "spec/" + archiveDir
	active      = "spec/" + activeDir
)

var (
	// repoPathRe finds a path under a top-level directory of the repository
	// in free text (YAML values, Markdown prose).
	repoPathRe = regexp.MustCompile(`(?:^|[^A-Za-z0-9_./<{$*-])((?:internal|cmd|spec|docs|tools|prompts|profiles)/[A-Za-z0-9_./*<>{}-]*[A-Za-z0-9_/*>}])`)
	decisionRe = regexp.MustCompile(`\bD-\d{3}\b`)
)

// DocDrift returns one message per problem, sorted:
//   - a path cited in spec/design/*.yaml or docs/dev/plan.md that is neither a
//     file nor a directory of the tree (packages listed under planned: in
//     modules.yaml and lines marked "docpath:ignore" are exempt; globs and
//     templates are not paths);
//   - a decision cited in docs/dev/plan.md whose status is superseded.
func DocDrift(t Tree) []string {
	exists := map[string]bool{}
	for _, f := range t.Files {
		exists[f] = true
		for d := f; strings.Contains(d, "/"); {
			d = d[:strings.LastIndex(d, "/")]
			exists[d] = true
		}
	}
	planned := plannedPackages(t)
	var out []string
	for _, f := range t.Files {
		isDesign := strings.HasPrefix(f, designDir) && strings.HasSuffix(f, ".yaml")
		if !isDesign && f != PlanDoc {
			continue
		}
		body, err := t.Read(f)
		if err != nil {
			out = append(out, fmt.Sprintf("%s: cannot read: %v", f, err))
			continue
		}
		for i, line := range strings.Split(body, "\n") {
			if strings.Contains(line, driftIgnore) {
				continue
			}
			for _, m := range repoPathRe.FindAllStringSubmatch(line, -1) {
				p := strings.TrimRight(m[1], "/")
				if strings.ContainsAny(p, "*<>{}") || exists[p] || exists[symbolOwner(p)] || underPlanned(p, planned) {
					continue
				}
				out = append(out, fmt.Sprintf("%s:%d: cited path %s does not exist", f, i+1, p))
			}
		}
	}
	out = append(out, supersededInPlan(t)...)
	sort.Strings(out)
	return out
}

// symbolOwner turns "internal/x/y.Func" (a Go symbol cited with its package)
// into the package path; any other path is returned unchanged.
func symbolOwner(p string) string {
	i := strings.LastIndex(p, ".")
	if i < 0 || i < strings.LastIndex(p, "/") || i+1 >= len(p) || p[i+1] < 'A' || p[i+1] > 'Z' {
		return p
	}
	return p[:i]
}

func plannedPackages(t Tree) []string {
	body, err := t.Read(modulesFile)
	if err != nil {
		return nil
	}
	var doc struct {
		Planned []struct {
			Package string `yaml:"package"`
		} `yaml:"planned"`
	}
	if yaml.Unmarshal([]byte(body), &doc) != nil {
		return nil
	}
	var out []string
	for _, p := range doc.Planned {
		out = append(out, p.Package)
	}
	return out
}

func underPlanned(p string, planned []string) bool {
	for _, q := range planned {
		if p == q || strings.HasPrefix(p, q+"/") {
			return true
		}
	}
	return false
}

func supersededInPlan(t Tree) []string {
	if !slices.Contains(t.Files, PlanDoc) || !slices.Contains(t.Files, decisions) {
		return nil // not a foreman tree: nothing to compare
	}
	plan, err := t.Read(PlanDoc)
	if err != nil {
		return nil // DocDrift already reported the unreadable file
	}
	var doc struct {
		Decisions []struct {
			ID     string `yaml:"id"`
			Status string `yaml:"status"`
		} `yaml:"decisions"`
	}
	names := []string{decisions}
	for _, f := range t.Files {
		if (strings.HasPrefix(f, archive) || strings.HasPrefix(f, active)) && strings.HasSuffix(f, ".yaml") {
			names = append(names, f)
		}
	}
	for _, name := range names {
		body, err := t.Read(name)
		if err != nil {
			return []string{name + ": cannot read: " + err.Error()}
		}
		var part = doc
		part.Decisions = nil
		if err := yaml.Unmarshal([]byte(body), &part); err != nil {
			return []string{name + ": " + err.Error()}
		}
		doc.Decisions = append(doc.Decisions, part.Decisions...)
	}
	status := map[string]string{}
	for _, d := range doc.Decisions {
		status[d.ID] = d.Status
	}
	var out []string
	for i, line := range strings.Split(plan, "\n") {
		for _, id := range decisionRe.FindAllString(line, -1) {
			if status[id] == "superseded" {
				out = append(out, fmt.Sprintf("%s:%d: cites %s, which is superseded (cite the decision that replaced it)", PlanDoc, i+1, id))
			}
		}
	}
	return out
}
