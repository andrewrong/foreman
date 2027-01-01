package wincap

import (
	"cmp"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/andrewrong/foreman/prompts"
)

// SkillName is the skill that holds the usage of every ability.
const SkillName = "window-abilities"

// ShortList is the section of a window's startup text: one line per ability.
func (s Set) ShortList() string {
	var b strings.Builder
	b.WriteString("## Abilities\n\nLoad the " + SkillName + " skill (`/" + SkillName + "`) for how to use one.\n\n")
	for _, a := range s.List {
		b.WriteString("- " + a.label() + ": ")
		if a.Off != "" {
			b.WriteString("NOT AVAILABLE: " + a.Off + " (ask " + cmp.Or(a.Ask, "main") + ")\n")
			continue
		}
		b.WriteString(a.When + "\n")
	}
	if len(s.Problems) > 0 {
		b.WriteString("\nThe ability registry has problems; tell the owner:\n")
		for _, p := range s.Problems {
			b.WriteString("- " + p.En + "\n")
		}
	}
	return b.String()
}

// diagnosingSkill is also the pipeline's name for it (prompts/skills).
const diagnosingSkill = "diagnosing-bugs"

// Skill is one generated SKILL.md of a window.
type Skill struct{ Name, Text string }

// Skills are every skill a window is given.
type Skills []Skill

// Skills returns window-abilities and the skill of each ability that has one.
func (s Set) Skills() Skills {
	out := Skills{{SkillName, s.abilities()}}
	if slices.ContainsFunc(s.List, func(a Ability) bool { return a.Name == diagnosingSkill }) {
		out = append(out, Skill{diagnosingSkill, diagnosing(s.foreman)})
	}
	return out
}

// diagnosing is the pipeline's text behind the rules of a requirement window.
func diagnosing(foreman string) string {
	return "---\nname: " + diagnosingSkill + "\ndescription: Diagnosis loop for a bug or performance regression whose cause is not obvious. " +
		"Use before writing the requirement.\n---\n\n# Diagnosing bugs in a requirement window\n\n" +
		"The method below is the one foreman's pipeline uses. Where it speaks of the pipeline, of the requirement it is fixing, " +
		"of a context with failing tests, or of editing and committing, these rules win:\n" +
		"- Never edit the project and never commit. Reproduce in a copy under $TMPDIR; instrument and try a fix only in that copy.\n" +
		"- Read live evidence with `" + foreman + " prod` (the window-abilities skill says how).\n" +
		"- You may ask the owner.\n" +
		"- Do not deliver a fix. Put the cause, the command that shows it, its output and the hypothesis that held into the requirement.\n\n" +
		prompts.SkillBody(diagnosingSkill)
}

// abilities is the SKILL.md of window-abilities.
func (s Set) abilities() string {
	var b strings.Builder
	b.WriteString("---\nname: " + SkillName + "\ndescription: How to use each ability of this foreman window (prod logs and databases, " +
		"web, requirements, waiting, configuration, local scripts). Load before using one.\n---\n\n# Window abilities\n")
	for _, a := range s.List {
		b.WriteString("\n## " + a.label() + "\n\n" + a.When + "\n\n")
		if a.Off != "" {
			b.WriteString("NOT AVAILABLE: " + a.Off + ". Ask " + cmp.Or(a.Ask, "main") + "; do not keep trying.\n\n")
		}
		if a.How != "" {
			b.WriteString(strings.TrimRight(a.How, "\n") + "\n")
		}
		if a.Replaces != "" {
			b.WriteString("\nReplaces: " + a.Replaces + "\n")
		}
		if a.Ask != "" && a.Off == "" {
			b.WriteString("\nIf it does not work, ask " + a.Ask + ".\n")
		}
	}
	return b.String()
}

// LoadFlag is how claude is handed the skills, as a plugin of the one session
// (D-717): for a directory given by --add-dir it asks whether to trust it, and
// starts without it by default.
const LoadFlag = "--plugin-dir"

// pluginManifest names the plugin the skills are part of.
const pluginManifest = `{"name":"foreman","version":"1.0.0","description":"Abilities of this foreman window"}`

// writeSkills writes the skills as a plugin under the window's directory,
// outside every repository and ~/.claude, and returns the plugin's directory. A
// running window reads it and may have noted a skill's path, so only what
// differs is written, always at the same path.
func writeSkills(windowDir string, skills Skills) (string, error) {
	root := filepath.Join(windowDir, "abilities")
	all := filepath.Join(root, "skills")
	// A skill of an earlier start that this one does not have must go.
	have, _ := os.ReadDir(all)
	for _, d := range have {
		if !slices.ContainsFunc(skills, func(k Skill) bool { return k.Name == d.Name() }) {
			if err := os.RemoveAll(filepath.Join(all, d.Name())); err != nil {
				return "", err
			}
		}
	}
	if err := writeChanged(filepath.Join(root, ".claude-plugin", "plugin.json"), pluginManifest); err != nil {
		return "", err
	}
	return root, writeSkillFiles(all, skills)
}

func writeSkillFiles(dir string, skills Skills) error {
	for _, k := range skills {
		if err := writeChanged(filepath.Join(dir, k.Name, "SKILL.md"), k.Text); err != nil {
			return err
		}
	}
	return nil
}

func writeChanged(path, text string) error {
	if b, err := os.ReadFile(path); err == nil && string(b) == text {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return os.WriteFile(path, []byte(text), 0o600)
}

// oldLayout is abilities/.claude, where a start before D-717 had the skills, if
// it is there as the directory foreman made; a link is nobody's to follow.
func oldLayout(windowDir string) (string, bool) {
	dir := filepath.Join(windowDir, "abilities", ".claude")
	info, err := os.Lstat(dir)
	return dir, err == nil && info.IsDir()
}

// startSkills is writeSkills for a new session, which loads the plugin alone:
// the old layout goes.
func startSkills(windowDir string, skills Skills) (string, error) {
	if dir, ok := oldLayout(windowDir); ok {
		if err := os.RemoveAll(dir); err != nil {
			return "", err
		}
	}
	return writeSkills(windowDir, skills)
}

// Refresh brings the skills of a running window up to date where a start gave it
// some (D-726), also in the old layout, whose paths its session may be reading.
// A window without skills gets none.
func Refresh(windowDir string, skills Skills) error {
	if info, err := os.Stat(filepath.Join(windowDir, "abilities")); err != nil || !info.IsDir() {
		return nil
	}
	if _, err := writeSkills(windowDir, skills); err != nil {
		return err
	}
	if dir, ok := oldLayout(windowDir); ok {
		return writeSkillFiles(filepath.Join(dir, "skills"), skills)
	}
	return nil
}

// Missing is, for `window list`, what a probe or a script check found the
// window lacks; "" when nothing.
func (s Set) Missing() string {
	var names []string
	for _, a := range s.List {
		if a.Off != "" && (a.probed || a.Script != "") {
			names = append(names, a.label())
		}
	}
	if len(names) == 0 {
		return ""
	}
	return "  缺：" + strings.Join(names, "、")
}

// ProblemLines says every registry problem of the sets once, for the owner.
func ProblemLines(sets []Set) string {
	var said []string
	for _, s := range sets {
		for _, p := range s.Problems {
			if line := "能力登记问题：" + p.Zh + "\n"; !slices.Contains(said, line) {
				said = append(said, line)
			}
		}
	}
	return strings.Join(said, "")
}

// Table is `window list --caps`: which window has which ability.
func Table(ids []string, sets []Set) string {
	var labels []string
	for _, s := range sets {
		for _, a := range s.List {
			if !slices.Contains(labels, a.label()) {
				labels = append(labels, a.label())
			}
		}
	}
	var b strings.Builder
	b.WriteString("| 能力 | " + strings.Join(ids, " | ") + " |\n|" + strings.Repeat("---|", len(ids)+1) + "\n")
	for _, l := range labels {
		b.WriteString("| " + l + " |")
		for _, s := range sets {
			cell := "—"
			if i := slices.IndexFunc(s.List, func(a Ability) bool { return a.label() == l }); i >= 0 {
				cell = "有"
				if s.List[i].Off != "" {
					cell = "不可用"
				}
			}
			b.WriteString(" " + cell + " |")
		}
		b.WriteString("\n")
	}
	return b.String()
}
