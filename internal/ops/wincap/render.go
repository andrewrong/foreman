package wincap

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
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

// Text is all of them, for the digest of what a window started with.
func (s Skills) Text() string {
	var b strings.Builder
	for _, k := range s {
		b.WriteString(k.Text)
	}
	return b.String()
}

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
// starts without it by default. `window list` compares it too.
const LoadFlag = "--plugin-dir"

// pluginManifest names the plugin the skills are part of.
const pluginManifest = `{"name":"foreman","version":"1.0.0","description":"Abilities of this foreman window"}`

// writeSkills writes the skills as a plugin under the window's directory,
// outside every repository and ~/.claude, and returns the plugin's directory.
func writeSkills(windowDir string, skills Skills) (string, error) {
	root := filepath.Join(windowDir, "abilities")
	all := filepath.Join(root, "skills")
	// A skill of an earlier start that this one does not have must go, and so
	// must the layout of a start before D-717.
	for _, old := range []string{all, filepath.Join(root, ".claude")} {
		if err := os.RemoveAll(old); err != nil {
			return "", err
		}
	}
	manifest := filepath.Join(root, ".claude-plugin")
	if err := os.MkdirAll(manifest, 0o700); err != nil {
		return "", err
	}
	if err := os.WriteFile(filepath.Join(manifest, "plugin.json"), []byte(pluginManifest), 0o600); err != nil {
		return "", err
	}
	for _, k := range skills {
		dir := filepath.Join(all, k.Name)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return "", err
		}
		if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(k.Text), 0o600); err != nil {
			return "", err
		}
	}
	return root, nil
}

// digestFile records, outside what the window can write, what it was started with.
const digestFile = "instructions.sha256"

func digest(text string) []byte {
	sum := sha256.Sum256([]byte(text))
	return []byte(hex.EncodeToString(sum[:]) + "\n")
}

// record keeps the digest of the instructions a window starts with.
func record(windowDir, instructions string) error {
	return os.WriteFile(filepath.Join(windowDir, digestFile), digest(instructions), 0o600)
}

// Stale tells whether a running window was started with other instructions. A
// window without a record was started before records, with older ones.
func Stale(windowDir, instructions string) bool {
	have, err := os.ReadFile(filepath.Join(windowDir, digestFile))
	return err != nil || string(have) != string(digest(instructions))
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

// Start writes what a starting window needs and returns claude's arguments for
// it. Neither write may keep the window from opening: trouble goes to stderr.
// A window without its skills keeps no record, so `window list` marks it.
func Start(windowDir string, skills Skills, instructions string, stderr io.Writer) (args []string) {
	dir, err := writeSkills(windowDir, skills)
	if err != nil {
		fmt.Fprintf(stderr, "foreman window: 能力说明 skill 未生成：%v\n", err)
		_ = os.Remove(filepath.Join(windowDir, digestFile))
		return nil
	}
	if err := record(windowDir, instructions); err != nil {
		fmt.Fprintf(stderr, "foreman window: 未记录启动说明：%v\n", err)
	}
	return []string{LoadFlag, dir}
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
