package sched

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/andrewrong/foreman/internal/pipeline/lifecycle"
	"github.com/andrewrong/foreman/internal/spec/model"
)

// projects returns the projects of deps: the legacy single-project fields of
// Deps (when Project is set) first, then Deps.Projects.
func (d Deps) projects() []Project {
	var out []Project
	if d.Project != "" {
		out = append(out, Project{Name: d.Project, Slots: d.Slots, Forge: d.Forge, Workspace: d.Workspace,
			Code: d.Code, Review: d.Review, Intake: d.Intake, Check: d.Check, Integrate: d.Integrate, Merge: d.Merge})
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
		s.dr = lifecycle.New(lifecycle.Deps{DB: s.d.DB, Engine: s.d.Engine, Clock: s.d.Clock, Home: s.d.Home, Constitution: s.d.Constitution, BranchHead: s.d.BranchHead, RemoteHead: s.d.RemoteHead, L0Env: s.l0Env, ProgramProbe: s.programProbe, Accepting: s.d.Accepting, Files: s.d.Files,
			Names: s.Projects, Resolve: s.resolve})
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

// Drafts is the inbox and the owner's intake conversation (package draft).
func (s *Scheduler) Drafts() *lifecycle.Drafts {
	if s == nil {
		return nil
	}
	s.index()
	return s.dr
}

// resolve is the project name of a requirement, false when it is not served.
func (s *Scheduler) resolve(reqID string) (string, bool) {
	p := s.pj(reqID)
	if p == nil {
		return "", false
	}
	return p.Name, true
}

// opens is serves and the project's Served gate is open.
func (s *Scheduler) opens(reqID string) bool {
	p := s.pj(reqID)
	return p != nil && p.Open()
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

// programProbe asks the named project's check environment which programs do not
// resolve (D-309); an error where the project cannot be asked.
func (s *Scheduler) programProbe(ctx context.Context, project string, programs []string) ([]string, error) {
	s.index()
	if p := s.projects[project]; p != nil && p.ProgramProbe != nil {
		return p.ProgramProbe(ctx, programs)
	}
	return nil, fmt.Errorf("project %q has no check environment to ask", project)
}

// l0Env is what the named project's L0 provides (D-296); empty for an unknown one.
func (s *Scheduler) l0Env(project string) LocalEnv {
	s.index()
	if p := s.projects[project]; p != nil {
		return p.LocalEnv
	}
	return LocalEnv{}
}
