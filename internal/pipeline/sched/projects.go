package sched

import (
	"fmt"
	"sort"
	"strings"

	"github.com/andrewrong/foreman/internal/pipeline/lifecycle"
	"github.com/andrewrong/foreman/internal/spec/model"
)

// Project is the per-project part of Deps (D-100 ①): everything that touches
// one repository, mirror, integration directory or sandbox policy. Workers,
// the Gate, the quota meters, the Engine and the database are shared by all
// projects, so priorities are compared across projects.
type Project struct {
	Name      string
	Slots     Slots
	Forge     Forge
	Workspace Workspace

	Code   SessionStage
	Review SessionStage
	// Plan, Rescue and Intake: see Deps.
	Plan   SessionStage
	Rescue SessionStage
	Intake SessionStage

	Check     CheckStage
	Integrate IntegrateStage
	Merge     MergeStage

	// Cleanup, if set, removes what a dropped requirement of this project left
	// behind (session repo, pull request, remote branch).
	Cleanup lifecycle.Cleaner

	// CodeOpen, if set, is asked before a code step of this project is
	// dispatched; false keeps the step queued (D-104: the project's default
	// branch fails its own L0, so a session's L0 failures would be the base's).
	// Review, integrate and merge are not affected.
	CodeOpen func() bool

	// Served, if set, is asked before anything of this project moves: a step
	// is dispatched, a Run reconciled (so nothing is pushed and no pull
	// request opened), a planner, rescuer or intake session started. False
	// holds all of it; Runs already started are not killed. Onboarding
	// (OB-4..OB-8, D-127) is what answers; nil means served.
	Served func() bool
}

// open reports whether the project may be served now (Project.Served).
func (p *Project) open() bool { return p.Served == nil || p.Served() }

// projects returns the projects of deps: the legacy single-project fields of
// Deps (when Project is set) first, then Deps.Projects.
func (d Deps) projects() []Project {
	var out []Project
	if d.Project != "" {
		out = append(out, Project{Name: d.Project, Slots: d.Slots, Forge: d.Forge, Workspace: d.Workspace,
			Code: d.Code, Review: d.Review, Plan: d.Plan, Rescue: d.Rescue, Intake: d.Intake, Check: d.Check, Integrate: d.Integrate, Merge: d.Merge})
	}
	return append(out, d.Projects...)
}

// checkProjects validates the project list and indexes it by name.
func checkProjects(list []Project) (map[string]*Project, []string, error) {
	byName := map[string]*Project{}
	var missing []string
	for i := range list {
		p := &list[i]
		if p.Name == "" {
			missing = append(missing, "project name")
			continue
		}
		if byName[p.Name] != nil {
			return nil, nil, fmt.Errorf("sched: project %q given twice", p.Name)
		}
		byName[p.Name] = p
		for name, ok := range map[string]bool{"Forge": p.Forge != nil, "Workspace": p.Workspace != nil, "Code": p.Code != nil,
			"Review": p.Review != nil, "Check": p.Check != nil, "Integrate": p.Integrate != nil, "Merge": p.Merge != nil} {
			if !ok {
				missing = append(missing, p.Name+"."+name)
			}
		}
	}
	if len(list) == 0 {
		missing = append(missing, "Project", "Forge", "Workspace", "Code", "Review", "Check", "Integrate", "Merge")
	}
	return byName, missing, nil
}

// index builds the lookup tables on first use, so a Scheduler assembled
// without New (tests) still finds its projects.
func (s *Scheduler) index() {
	s.once.Do(func() {
		s.dr = lifecycle.New(lifecycle.Deps{DB: s.d.DB, Engine: s.d.Engine, Clock: s.d.Clock, Home: s.d.Home, Constitution: s.d.Constitution,
			Names: s.Projects, Resolve: s.resolve})
		s.pl = lifecycle.Planning{DB: s.d.DB, Engine: s.d.Engine, Constitution: s.d.Constitution, Logf: s.logf}
		if s.projects != nil {
			return
		}
		list := s.d.projects()
		s.projects = map[string]*Project{}
		for i := range list {
			s.projects[list[i].Name] = &list[i]
			s.order = append(s.order, list[i].Name)
		}
	})
}

// Projects lists the names of the projects this scheduler serves, sorted.
func (s *Scheduler) Projects() []string {
	s.index()
	names := make([]string, 0, len(s.projects))
	for n := range s.projects {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

// pj is the project of a requirement (or of a step, run or ask of it); nil
// when this daemon does not serve it (its project file was removed).
//
// An id that is not R-<project>-<n> (fixtures, hand-made ids) belongs to the
// sole project when there is exactly one, and to none otherwise.
func (s *Scheduler) pj(reqID string) *Project {
	s.index()
	name := model.ProjectOf(reqID)
	if name == "" && len(s.projects) == 1 {
		return s.projects[s.order[0]]
	}
	return s.projects[name]
}

// nameOf is the name of the requirement's project, as pj resolves it.
func (s *Scheduler) nameOf(reqID string) string {
	if p := s.pj(reqID); p != nil {
		return p.Name
	}
	return model.ProjectOf(reqID)
}

func (s *Scheduler) anyIntake() bool {
	s.index()
	for _, p := range s.projects {
		if p.Intake != nil {
			return true
		}
	}
	return false
}

func (s *Scheduler) anyPlan() bool {
	s.index()
	for _, p := range s.projects {
		if p.Plan != nil {
			return true
		}
	}
	return false
}

func (s *Scheduler) anyRescue() bool {
	s.index()
	for _, p := range s.projects {
		if p.Rescue != nil {
			return true
		}
	}
	return false
}

// Drafts is the inbox and the owner's intake conversation (package draft).
func (s *Scheduler) Drafts() *lifecycle.Drafts {
	s.index()
	return s.dr
}

// planning is the database side of the planner stage (package planning).
func (s *Scheduler) planning() lifecycle.Planning {
	s.index()
	return s.pl
}

// resolve is the project name of a requirement, false when it is not served.
func (s *Scheduler) resolve(reqID string) (string, bool) {
	p := s.pj(reqID)
	if p == nil {
		return "", false
	}
	return p.Name, true
}

// serves reports whether the requirement's project is served.
func (s *Scheduler) serves(reqID string) bool { return s.pj(reqID) != nil }

// opens is serves and the project's Served gate is open.
func (s *Scheduler) opens(reqID string) bool {
	p := s.pj(reqID)
	return p != nil && p.open()
}

// pjOf is pj for call sites that need a project to go on: an unserved
// requirement is an error there.
func (s *Scheduler) pjOf(reqID string) (*Project, error) {
	if p := s.pj(reqID); p != nil {
		return p, nil
	}
	return nil, fmt.Errorf("sched: %s belongs to project %q, which this foreman does not serve (serving %s)",
		reqID, model.ProjectOf(reqID), strings.Join(s.Projects(), ", "))
}
