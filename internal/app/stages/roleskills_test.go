package stages

import (
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/pipeline/sched"
)

// D-245: the skills the registry names for a role reach its Request, and the
// bug-only skill reaches only the coder of a bug requirement.
func TestSessionRequestCarriesRoleSkills(t *testing.T) {
	t.Parallel()
	s := Session{}
	req := func(role, kind string) []string {
		job := sched.SessionJob{RunID: "r1", StepID: "r/S1", Role: role, Brief: sched.Brief{Role: role, StepID: "r/S1", Goal: "g", ReqKind: kind}}
		var names []string
		for _, sk := range s.request(job).Skills {
			if strings.TrimSpace(sk.Body) == "" {
				t.Errorf("%s skill %s has an empty body", role, sk.Name)
			}
			names = append(names, sk.Name)
		}
		return names
	}
	for _, c := range []struct {
		role, kind, want string
	}{
		{"coder", "feature", ""},
		{"coder", "bug", "diagnosing-bugs"},
		{"author", "feature", "codebase-design"},
		{"reviewer", "feature", "codebase-design,code-review"},
		{"intake", "", "grilling"},
		{"rescuer", "feature", ""},
	} {
		if got := strings.Join(req(c.role, c.kind), ","); got != c.want {
			t.Errorf("%s/%s skills = %q, want %q", c.role, c.kind, got, c.want)
		}
	}
}
