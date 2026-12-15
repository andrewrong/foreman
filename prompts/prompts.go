// Package prompts embeds the role prompts (prompts/<role>.md). They are part of
// the behaviour and are versioned and size-checked (F9) like code.
package prompts

import (
	"embed"
	"fmt"
	"strings"
)

//go:embed *.md skills/*.md
var files embed.FS

// Role returns the prompt of a role ("planner", "intake", "coder", "reviewer").
// An unknown role is a programming error, so it panics.
func Role(name string) string { return RoleWith(name, nil) }

// RoleWith is Role with the foreman prod subcommands given (nil means
// DefaultProdCommands); {prod} in the prompt is replaced by their rendering.
func RoleWith(name string, prod []ProdCommand) string {
	b, err := files.ReadFile(name + ".md")
	if err != nil {
		panic(fmt.Sprintf("prompts: no prompt for role %q", name))
	}
	return strings.ReplaceAll(string(b), "{prod}", strings.TrimSpace(ProdHelp("foreman", prod)))
}
