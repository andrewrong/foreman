package cikit

import (
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/andrewrong/foreman/internal/config/schema"
	"github.com/andrewrong/foreman/internal/spec/model"
)

// Gap is a job (Steps empty: the whole job) or the steps of a job that no
// covered [[ci]] row names.
type Gap struct {
	Job   Job
	Steps []Step
}

// Report is the comparison of a project's [[ci]] rows with its CI inventory.
type Report struct {
	Jobs    []Job
	Gaps    []Gap
	Unknown []string // [[ci]] row names that match nothing in the workflow files
	NoRows  bool     // the project declares no [[ci]] at all
	Rows    []schema.CICheck
	have    map[string]bool
	now     time.Time
}

// Count is the number of gaps: every gap job or step, and "no [[ci]]" as one
// when the project declares none and the workflows have nothing to list.
func (r Report) Count() int {
	n := 0
	for _, g := range r.Gaps {
		n += max(1, len(g.Steps))
	}
	if n == 0 && r.NoRows {
		return 1
	}
	return n
}

// Compare lists what the workflow files run that no covered row names. A row
// covers by workflow+job(+step) keys or, when it has none, by its name against
// the job's name or id, "<workflow> / <job>", or a step name. Rows matching
// nothing are reported as unknown, never guessed at.
func Compare(jobs []Job, p schema.Project, profiles []model.Profile, now time.Time) Report {
	r := Report{Jobs: jobs, Rows: p.CI, NoRows: len(p.CI) == 0, have: schema.L0Set(p, profiles), now: now}
	matched := make([]bool, len(p.CI))
	for _, j := range jobs {
		stepCovered := map[int]bool{}
		jobCovered := false
		for i, c := range p.CI {
			job, step := rowTarget(c, j)
			if !job && step == 0 {
				continue
			}
			matched[i] = true
			if !schema.RowCovered(c, r.have, now) {
				continue
			}
			if step == 0 {
				jobCovered = true
			} else {
				stepCovered[step] = true
			}
		}
		if jobCovered {
			continue
		}
		var open []Step
		for _, s := range j.Steps {
			if !stepCovered[s.Index] {
				open = append(open, s)
			}
		}
		switch {
		case j.Reusable:
			r.Gaps = append(r.Gaps, Gap{Job: j})
		case len(open) > 0:
			r.Gaps = append(r.Gaps, Gap{Job: j, Steps: open})
		}
	}
	for i, c := range p.CI {
		if !matched[i] {
			r.Unknown = append(r.Unknown, c.Name)
		}
	}
	return r
}

// rowTarget says what row c names in job j: the whole job (job), or one step
// (step, 1-based), or nothing.
func rowTarget(c schema.CICheck, j Job) (job bool, step int) {
	if c.Workflow != "" {
		if path.Base(c.Workflow) != j.File || (c.Job != j.ID && c.Job != j.Name) {
			return false, 0
		}
		if c.Step == "" {
			return true, 0
		}
		for _, s := range j.Steps {
			if stepIs(s, c.Step) {
				return false, s.Index
			}
		}
		return false, 0
	}
	if MatchCheckName(j, c.Name) {
		return true, 0
	}
	for _, s := range j.Steps {
		if s.Name != "" && s.Name == c.Name {
			return false, s.Index
		}
	}
	return false, 0
}

func stepIs(s Step, key string) bool {
	return key == s.Name || key == s.ID || key == "#"+strconv.Itoa(s.Index)
}

// MatchCheckName reports whether a GitHub check run or [[ci]] row name names
// job j: its display name or id, the "<workflow> / <job>" form, or a matrix
// run "<job> (<values>)" (a matrix is one job).
func MatchCheckName(j Job, name string) bool {
	for _, n := range []string{j.Name, j.ID} {
		if name == n || strings.HasPrefix(name, n+" (") {
			return true
		}
	}
	return name == j.Workflow+" / "+j.Name || name == j.Workflow+" / "+j.ID
}

// RowFor finds the [[ci]] row and job a failing check run name belongs to.
// job is false when the name matches no job of the workflow files. file is the
// base name of the workflow file of the failing run, "" when unknown (D-319):
// jobs of different workflows may share a name, so with file set only that
// workflow's job counts; without it, a name that matches jobs in more than one
// workflow is ambiguous (ambiguous true, job false): never guessed at.
func (r Report) RowFor(name, file string) (j Job, row *schema.CICheck, job, ambiguous bool) {
	var cands []Job
	for _, jb := range r.Jobs {
		if MatchCheckName(jb, name) && (file == "" || jb.File == file) {
			cands = append(cands, jb)
		}
	}
	if len(cands) == 0 {
		return
	}
	if len(cands) > 1 && file == "" {
		for _, c := range cands[1:] {
			if c.File != cands[0].File {
				return j, nil, false, true
			}
		}
	}
	jb := cands[0]
	j, job = jb, true
	for i, c := range r.Rows {
		if rj, st := rowTarget(c, jb); (rj || st != 0) && schema.RowCovered(c, r.have, r.now) {
			row = &r.Rows[i]
			if rj {
				return
			}
		}
	}
	return
}

// Keys is the inventory as a sorted-stable list of "file#job" keys, compared
// between readings to tell that a check appeared or went away.
func Keys(jobs []Job) []string {
	out := make([]string, 0, len(jobs))
	for _, j := range jobs {
		out = append(out, j.Key())
	}
	return out
}
