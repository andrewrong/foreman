package policy

import (
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"sync"
)

// Undeclared is a tool a project runs that mise does not provide (D-383).
type Undeclared struct {
	Tool string
	Via  string // the file or command that named it
}

// Hint says how to fix it.
func (u Undeclared) Hint() string {
	return "declare " + u.Tool + " in the project's mise.toml"
}

// SystemTool says whether name is a system tool: an executable in /usr/bin or
// /bin. Nothing else is available to a sandboxed run except through mise.
func SystemTool(name string) bool {
	for _, d := range []string{"/usr/bin", "/bin"} {
		if fi, err := os.Stat(filepath.Join(d, name)); err == nil && !fi.IsDir() {
			return true
		}
	}
	return false
}

// CheckTools returns the tools of uses that are neither declared in mise
// (D-085) nor system tools. A language toolchain is never granted ad hoc: its
// directories come from the project's own mise.toml.
func CheckTools(uses []ToolUse) []Undeclared {
	var out []Undeclared
	for _, u := range uses {
		if !u.Mise && !SystemTool(u.Tool) {
			out = append(out, Undeclared{Tool: u.Tool, Via: u.Source})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Tool < out[j].Tool })
	return out
}

// ToolReport holds, per project, the tools its commands and toolchain files
// need that its mise.toml does not declare (D-383). It is recomputed when a
// toolchain file changes on the default branch and when an acceptance program
// names a new tool; each finding is logged once per project.
type ToolReport struct {
	log *slog.Logger

	mu       sync.Mutex
	base     map[string][]ToolUse // from the tree and the commands
	extra    map[string][]ToolUse // from acceptance programs
	found    map[string][]Undeclared
	reported map[string]bool
}

// NewToolReport returns an empty report that logs to log.
func NewToolReport(log *slog.Logger) *ToolReport {
	return &ToolReport{log: log, base: map[string][]ToolUse{}, extra: map[string][]ToolUse{},
		found: map[string][]Undeclared{}, reported: map[string]bool{}}
}

// Refresh recomputes project's report from its tree and commands (l0, ci).
func (r *ToolReport) Refresh(project string, tree ToolTree, commands [][]string) {
	if r == nil {
		return
	}
	uses := ToolUses(tree, commands)
	r.mu.Lock()
	r.base[project] = uses
	r.mu.Unlock()
	r.resolve(project)
}

// AddPrograms adds programs named by source (an acceptance item) to project.
func (r *ToolReport) AddPrograms(project, source string, programs []string) {
	if r == nil {
		return
	}
	var us []ToolUse
	for _, p := range programs {
		for _, c := range commandTools([]string{p}) {
			us = append(us, ToolUse{Tool: c.tool, Source: source})
		}
	}
	r.mu.Lock()
	r.extra[project] = append(r.extra[project], us...)
	r.mu.Unlock()
	r.resolve(project)
}

// Undeclared are project's findings.
func (r *ToolReport) Undeclared(project string) []Undeclared {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]Undeclared(nil), r.found[project]...)
}

func (r *ToolReport) resolve(project string) {
	r.mu.Lock()
	byTool := map[string]*ToolUse{}
	for _, us := range [][]ToolUse{r.base[project], r.extra[project]} {
		for _, u := range us {
			if old, ok := byTool[u.Tool]; ok {
				old.Mise = old.Mise || u.Mise
				continue
			}
			u := u
			byTool[u.Tool] = &u
		}
	}
	r.mu.Unlock()
	markAliases(byTool)
	uses := make([]ToolUse, 0, len(byTool))
	for _, u := range byTool {
		uses = append(uses, *u)
	}
	found := CheckTools(uses)
	for _, u := range found {
		if r.first(project, u.Tool) {
			r.log.Warn("tool is not declared in mise.toml, so the sandbox cannot run it", "project", project,
				"tool", u.Tool, "via", u.Via, "hint", u.Hint())
		}
	}
	r.mu.Lock()
	r.found[project] = found
	r.mu.Unlock()
}

// first is true the first time key is seen for project.
func (r *ToolReport) first(project, tool string) bool {
	k := project + "\x00" + tool
	r.mu.Lock()
	defer r.mu.Unlock()
	seen := r.reported[k]
	r.reported[k] = true
	return !seen
}
