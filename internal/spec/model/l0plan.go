package model

import (
	"fmt"
	"path"
	"slices"
	"sort"
	"strings"
)

// Placeholders of profile commands (profiles.yaml common.placeholders).
const (
	PlaceholderFiles = "{files}"
	// PlaceholderGoPackages is expanded by the check stage (go list), not here.
	PlaceholderGoPackages = "{affected_go_packages}"
	PlaceholderRoot       = "{root}"
	PlaceholderPM         = "{pm}"
)

// L0Spec is what PlanL0 decides from.
type L0Spec struct {
	Profiles []Profile
	Roots    []Root
	// Changed are the step's changed files, repository-relative; ignored when All.
	Changed []string
	// All plans every root for the whole project (health check, OB-13): the
	// go commands keep their {affected_go_packages} (read as ./...), the other
	// languages run their full commands.
	All bool
	// OnlyLang, with All, limits the whole-project plan to one language: the
	// roots of the others are planned as untouched, prepare only (task 375: the
	// OB-13 base run of one language).
	OnlyLang     string
	Override     map[string]ProfileOverride // by language; "go" also carries the legacy top-level l0
	LegacyFullOn []string                   // project l0_full_on: repository-relative globs, read as go full_on
	Generated    func(string) bool          // .gitattributes linguist-generated
	// Exists tells whether a changed path is still in the checkout; {files}
	// names only those (a deleted file stays a change, but no linter can read
	// it). nil: all exist.
	Exists func(string) bool
	// PM is the package manager of a typescript root; nil or "" means npm.
	PM func(Root) string
	// Declared tells whether root declares the optional tool (kind is the
	// profile's file kind); nil means everything is declared.
	Declared func(r Root, kind, tool string) bool
	// MiseTools are the tools the project's mise.toml declares; nil switches
	// the tools gate off. A non-go language whose tools are not all declared
	// is skipped unless the project overrides its commands.
	MiseTools map[string]bool
	// PrepareUntouched: the project has project-wide L0 steps (D-167), which may
	// need what a root's prepare installs; an untouched root then still plans
	// its prepare commands (and nothing else), D-343.
	PrepareUntouched bool
}

// L0Cmd is one command of a root.
type L0Cmd struct {
	Argv    []string
	Prepare bool
	Skip    string // non-empty: not run, and why
}

// L0Root is the plan of one language root.
type L0Root struct {
	Root Root
	// Why is a one-line reason for the log ("3 changed file(s)", "full_on hit: go.mod").
	Why string
	// Untouched: the step changed nothing of this root; nothing runs except,
	// with L0Spec.PrepareUntouched, its prepare commands in Cmds (D-343).
	Untouched bool
	// Skip: the whole root is skipped (and why); nothing runs.
	Skip string
	// Full: the full commands were chosen (full_on hit or whole project).
	Full bool
	// AllGo: {affected_go_packages} means ./... (go root, full_on hit or All).
	AllGo bool
	// Files are the changed files of the root, relative to it.
	Files []string
	Cmds  []L0Cmd
}

// Runs reports whether the root has a command to run.
func (r L0Root) Runs() bool {
	if r.Untouched || r.Skip != "" {
		return false
	}
	for _, c := range r.Cmds {
		if c.Skip == "" && !c.Prepare {
			return true
		}
	}
	return false
}

// PlanL0 plans the L0 of a step: only the roots whose files the step changed
// get commands (test:l0-runs-only-touched-languages). The order is by language
// and directory.
func PlanL0(s L0Spec) []L0Root {
	roots := append([]Root(nil), s.Roots...)
	sort.Slice(roots, func(i, j int) bool {
		if roots[i].Lang != roots[j].Lang {
			return roots[i].Lang < roots[j].Lang
		}
		return roots[i].Dir < roots[j].Dir
	})
	var out []L0Root
	for _, r := range roots {
		p, ok := ProfileByLang(s.Profiles, r.Lang)
		if !ok || !s.Override[r.Lang].RootAllowed(r.Dir) {
			continue
		}
		out = append(out, planRoot(s, p, r, roots))
	}
	return out
}

// RootAllowed tells whether the project's [profile.<lang>] roots and
// exclude_roots (D-201) leave the root directory dir in.
func (o ProfileOverride) RootAllowed(dir string) bool {
	if slices.Contains(o.ExcludeRoots, dir) {
		return false
	}
	return len(o.Roots) == 0 || slices.Contains(o.Roots, dir)
}

func planRoot(s L0Spec, p Profile, r Root, all []Root) L0Root {
	pr := L0Root{Root: r}
	ov, hasOv := s.Override[p.Lang]
	files, fullHit := s.rootChanges(p, r, all)
	pr.Files = files
	hit := fullHit
	if h := Hits(globRules(s.LegacyFullOn), s.Changed); p.Lang == "go" && r.Dir == "." && hit == "" && len(h) > 0 {
		hit = "l0_full_on " + h[0] // legacy top-level l0 means [profile.go] l0 (D-100)
	}
	switch {
	case s.All && (s.OnlyLang == "" || s.OnlyLang == p.Lang):
		pr.Why = "whole project"
	case len(files) == 0 && hit == "":
		pr.Untouched, pr.Why = true, "no changed files"
		if s.PrepareUntouched && s.toolGate(p, hasOv && (ov.L0 != nil || ov.Full != nil)) == "" {
			pr.Cmds = s.prepareOnly(p, r)
		}
		return pr
	case hit != "":
		pr.Why = "full_on hit: " + hit
	default:
		pr.Why = fmt.Sprintf("%d changed file(s)", len(files))
	}
	if why := s.toolGate(p, hasOv && (ov.L0 != nil || ov.Full != nil)); why != "" {
		pr.Skip = why
		return pr
	}
	cmds, full := p.L0, false
	if hasOv && ov.L0 != nil {
		cmds = *ov.L0
	}
	useFull := hit != "" || s.All
	if p.Lang == "go" {
		pr.AllGo = useFull
		useFull = useFull && hasOv && ov.Full != nil && !s.All // go keeps its placeholder; only an explicit full replaces it
	}
	if useFull {
		cmds, full = p.Full, true
		if hasOv && ov.Full != nil {
			cmds = *ov.Full
		}
	}
	pr.Full = full
	if (hasOv && ov.L0 != nil && len(*ov.L0) == 0 && !full) || (full && len(cmds) == 0) {
		pr.Skip = "commands switched off by the project's [profile." + p.Lang + "]"
		if s.PrepareUntouched { // D-350: the tool gate passed above; project-wide steps may need the install
			pr.Cmds = s.prepareOnly(p, r)
		}
		return pr
	}
	pr.Cmds = s.commands(p, r, cmds, full, s.presentFiles(r, files))
	return pr
}

// prepareOnly is the prepare commands of a root whose own commands do not run
// (D-343, D-350).
func (s L0Spec) prepareOnly(p Profile, r Root) []L0Cmd {
	var out []L0Cmd
	for _, a := range s.expandAll(p.Prepare, p, r, nil) {
		out = append(out, L0Cmd{Argv: a, Prepare: true})
	}
	return out
}

// toolGate is the skip reason of a non-go language whose mise tools are not
// all declared, unless the project overrode its commands.
func (s L0Spec) toolGate(p Profile, explicit bool) string {
	if p.Lang == "go" || s.MiseTools == nil || explicit {
		return ""
	}
	for _, t := range p.Tools {
		if !s.MiseTools[t] {
			return fmt.Sprintf("tool %s is not declared in mise.toml (OB-9): skipped until it is (or the project sets [profile.%s] l0)", t, p.Lang)
		}
	}
	return ""
}

// presentFiles are the changed files of the root that still exist.
func (s L0Spec) presentFiles(r Root, files []string) []string {
	if s.Exists == nil {
		return files
	}
	var out []string
	for _, f := range files {
		if s.Exists(join(r.Dir, f)) {
			out = append(out, f)
		}
	}
	return out
}

// commands expands the prepare and the chosen commands of a root.
func (s L0Spec) commands(p Profile, r Root, cmds [][]string, full bool, present []string) []L0Cmd {
	var out []L0Cmd
	for _, a := range s.expandAll(p.Prepare, p, r, present) {
		out = append(out, L0Cmd{Argv: a, Prepare: true})
	}
	for i, a := range s.expandAll(cmds, p, r, present) {
		c := L0Cmd{Argv: a, Skip: s.optionalSkip(p, r, a)}
		if len(present) == 0 && !full && contains(cmds[i], PlaceholderFiles) {
			c.Skip = "no changed file of the root is left to name in {files}"
		}
		out = append(out, c)
	}
	return out
}

// rootChanges returns the changed files that belong to root r (relative to
// it) and the first full_on hit among the files inside r that no deeper root
// of the same language owns.
func (s L0Spec) rootChanges(p Profile, r Root, all []Root) (files []string, hit string) {
	if s.All {
		return nil, ""
	}
	for _, f := range s.Changed {
		rel, in := r.Rel(f)
		if !in {
			// A manifest or lockfile of the workspace above the root counts as the root's own.
			if d := path.Dir(f); hit == "" && r.Dir != "." && (d == "." || strings.HasPrefix(r.Dir, d+"/")) && matchAny(p.FullOn, path.Base(f)) {
				hit = f
			}
			continue
		}
		if deeper(all, r, f) {
			continue
		}
		if hit == "" && matchAny(p.FullOn, rel) {
			hit = rel
		}
		if o, ok := Owner(s.Profiles, all, s.Generated, f); ok && o == r {
			files = append(files, rel)
		}
	}
	return files, hit
}

func deeper(all []Root, r Root, f string) bool {
	for _, o := range all {
		if o.Lang == r.Lang && len(o.Dir) > len(r.Dir) && o != r {
			if _, in := o.Rel(f); in {
				return true
			}
		}
	}
	return false
}

func globRules(globs []string) []Guardrail {
	var out []Guardrail
	for _, g := range globs {
		out = append(out, Guardrail{ID: g, Glob: g})
	}
	return out
}

func (s L0Spec) expandAll(cmds [][]string, p Profile, r Root, files []string) [][]string {
	var out [][]string
	for _, c := range cmds {
		out = append(out, s.expand(c, p, r, files))
	}
	return out
}

// expand substitutes {pm}, {root} and {files}; {affected_go_packages} stays.
// A file name that starts with "-" is made "./-..." so it cannot be read as a flag.
func (s L0Spec) expand(argv []string, p Profile, r Root, files []string) []string {
	pm := "npm"
	if s.PM != nil {
		if v := s.PM(r); v != "" {
			pm = v
		}
	}
	var out []string
	for _, a := range argv {
		if a == PlaceholderFiles {
			for _, f := range files {
				if strings.HasPrefix(f, "-") {
					f = "./" + f
				}
				out = append(out, f)
			}
			continue
		}
		a = strings.ReplaceAll(a, PlaceholderPM, pm)
		a = strings.ReplaceAll(a, PlaceholderRoot, r.Dir)
		out = append(out, a)
	}
	if pm == "bun" && len(argv) > 1 && argv[0] == PlaceholderPM && argv[1] == "exec" {
		out[1] = "run" // bun has no exec: its local-binary runner is "bun run" (D-349)
	}
	return BunNative(NpmNative(out, r.Dir, s.Exists))
}

func (s L0Spec) optionalSkip(p Profile, r Root, argv []string) string {
	if s.Declared == nil {
		return ""
	}
	for _, a := range argv {
		if kind, ok := p.OptionalTools[a]; ok && !s.Declared(r, kind, a) {
			return fmt.Sprintf("%s is not declared in %s of %s", a, kind, r.Dir)
		}
	}
	return ""
}
