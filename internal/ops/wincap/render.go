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

// Skill is the SKILL.md of window-abilities.
func (s Set) Skill() string {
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

// writeSkill writes the skill under the window's directory, outside every
// repository and ~/.claude, and returns the directory to hand to claude's
// --add-dir, whose .claude/skills claude loads.
func writeSkill(windowDir, skill string) (string, error) {
	root := filepath.Join(windowDir, "abilities")
	dir := filepath.Join(root, ".claude", "skills", SkillName)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	return root, os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(skill), 0o600)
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
func Start(windowDir, skill, instructions string, stderr io.Writer) (args []string) {
	if dir, err := writeSkill(windowDir, skill); err != nil {
		fmt.Fprintf(stderr, "foreman window: 能力说明 skill 未生成：%v\n", err)
	} else {
		args = []string{"--add-dir", dir}
	}
	if err := record(windowDir, instructions); err != nil {
		fmt.Fprintf(stderr, "foreman window: 未记录启动说明：%v\n", err)
	}
	return args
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
