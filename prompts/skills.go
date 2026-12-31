package prompts

import (
	"fmt"
	"sort"
	"strings"
)

// Skill is an embedded skill body (prompts/skills/<name>.md), adapted to the
// pipeline: no questions to the user, no sub-agents. spec/design/skills.yaml is
// the registry that names which roles get which skills; TestSkillBodiesMatchRegistry
// keeps SkillsFor and the registry in step (D-245).
type Skill struct{ Name, Body string }

// SkillNames returns the names of every embedded skill body.
func SkillNames() []string {
	ents, err := files.ReadDir("skills")
	if err != nil {
		panic(fmt.Sprintf("prompts: skills directory: %v", err))
	}
	var out []string
	for _, e := range ents {
		out = append(out, strings.TrimSuffix(e.Name(), ".md"))
	}
	sort.Strings(out)
	return out
}

// skillNames is the registry mirror: the skills a role gets, given the kind of
// the requirement ("bug", "feature", "chore"; empty when unknown).
func skillNames(role, reqKind string) []string {
	switch role {
	case "intake":
		return []string{"grilling"}
	case "coder":
		if reqKind == "bug" {
			return []string{"tdd", "codebase-design", "diagnosing-bugs"}
		}
		return []string{"tdd", "codebase-design"}
	case "reviewer":
		return []string{"codebase-design", "code-review"}
	}
	return nil
}

// SkillBody is the embedded body of one skill.
func SkillBody(name string) string {
	b, err := files.ReadFile("skills/" + name + ".md")
	if err != nil {
		panic(fmt.Sprintf("prompts: no skill body %q", name))
	}
	return string(b)
}

// SkillsFor returns the embedded skills injected into a role's session.
func SkillsFor(role, reqKind string) []Skill {
	var out []Skill
	for _, n := range skillNames(role, reqKind) {
		out = append(out, Skill{Name: n, Body: SkillBody(n)})
	}
	return out
}
