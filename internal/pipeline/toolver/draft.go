package toolver

import (
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/andrewrong/foreman/internal/spec/model"
)

// NewDraft is the requirement that makes a project's mise.toml, and every other
// pin of the same tools, follow the table. It is a draft like an owner's: it
// goes through the inbox validation when it is submitted.
func NewDraft(diffs []Diff) model.Draft {
	moves := make([]string, 0, len(diffs)) // "go 1.26.10 -> 1.27.2"
	seen := map[string]bool{}
	var names []string
	for _, d := range diffs {
		if !seen[d.Tool] {
			seen[d.Tool] = true
			names = append(names, d.Tool)
			moves = append(moves, fmt.Sprintf("%s %s -> %s", d.Tool, d.Have, d.Want))
		}
	}
	title := "Move tool versions to the central table: " + strings.Join(names, ", ")
	if utf8.RuneCountInString(title) > 80 {
		title = fmt.Sprintf("Move %d tool versions to the central table", len(names))
	}
	goal := "Make mise.toml pin exactly the central table's versions, and move every other pin of the same tools in the repo to them: " + strings.Join(moves, "; ") + "."
	if utf8.RuneCountInString(goal) > 500 {
		goal = "Make mise.toml pin exactly the central table's versions, and move every other pin of the same tools in the repo to them: " + strings.Join(names, ", ") + " (versions in change)."
	}
	touches := []string{"mise.toml"}
	list := strings.Join(moves, "; ")
	var pins []string
	for _, d := range diffs {
		pins = append(pins, pin(d))
	}
	return model.Draft{SchemaVersion: 1, Size: model.SizeS, Ready: true, Kind: "behavior", Layers: []string{"compute"}, EstLines: 100, Priority: string(model.P2),
		Spec: model.Spec{
			Title: title,
			Goal:  goal,
			Change: []string{
				"Set mise.toml [tools] to the table versions, each as the exact line `<key> = \"<version>\"` (no prefix, no latest, no trailing comment): " + strings.Join(pins, "; "),
				"Move every other pin of these tools in the repo to the same version: workflows, Dockerfiles (including image digests and checksums), .nvmrc, package.json engines and packageManager, the go directive in go.mod, tool versions in scripts.",
			},
			Boundaries: []string{
				"Change nothing unrelated: touch only the pins of the tools listed above, and add no tool to mise.toml that it does not declare.",
				"Where a workflow pins a version and can read it from mise.toml, go.mod or .nvmrc instead, prefer that, so later upgrades do not touch .github; changes under .github need the owner's approval (D-436).",
			},
			Hints: []string{
				"A Dockerfile that pins an image by digest needs the digest of the new tag, not just the tag; update checksums that belong to a downloaded tool version as well.",
				"Run the project's normal L0 checks after the change; they prove the rest of the pins still work.",
			},
			Outcome: []model.Acceptance{
				{ID: "A1", EARS: "系统应当使 mise.toml 中的工具版本精确等于中央版本表：" + list,
					Verify: model.VerifyCommand, VerifyDetail: acceptCommand(diffs), SandboxOK: true},
				{ID: "A2", EARS: "系统应当使仓库中这些工具的其余版本固定（工作流、Dockerfile、.nvmrc、package.json、go.mod、脚本）与 mise.toml 一致",
					Verify: model.VerifyReading, VerifyDetail: "审阅 diff：上述位置的版本与 mise.toml 一致，且没有无关改动"},
			}},
		SingleStep: &model.SingleStep{Goal: "Set mise.toml to the table versions and move the other pins of the same tools to them: " + strings.Join(names, ", ") + ".",
			Acceptance: []string{"A1", "A2"}, Touches: touches}}
}

// pin is the line mise.toml must hold for d: the key (quoted when TOML needs
// it) and the exact version.
func pin(d Diff) string {
	key := d.Key
	if !bareKey.MatchString(key) {
		key = `"` + key + `"`
	}
	return key + ` = "` + d.Want + `"`
}

var bareKey = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

// acceptCommand is the offline, deterministic check that mise.toml holds the
// table values: one whole-line match per key, all of which must hold.
func acceptCommand(diffs []Diff) string {
	var parts []string
	for _, d := range diffs {
		parts = append(parts, "grep -Fxq '"+pin(d)+"' mise.toml")
	}
	return strings.Join(parts, " && ")
}
