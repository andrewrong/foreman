package prompts

import (
	"strings"
	"testing"
)

// D-445: every role prompt and the CLI usage line are rendered from
// ProdCommands, so a subcommand added there shows up in all of them.
// test:prod-usage-single-source
func TestProdUsageSingleSource(t *testing.T) {
	cmds := append(DefaultProdCommands(), ProdCommand{"frobnicate <thing>", "does a new read"})
	rendered := map[string]string{
		"usage": ProdUsage(cmds), "coder": RoleWith("coder", cmds), "reviewer": RoleWith("reviewer", cmds), "intake": RoleWith("intake", cmds),
	}
	for name, text := range rendered {
		for _, want := range []string{"frobnicate <thing>", "http <service> [<path>]", `sql <db> "<SELECT>"`, "log <service>"} {
			if !strings.Contains(text, want) {
				t.Errorf("%s does not show %q:\n%s", name, want, text)
			}
		}
		if strings.Contains(text, "{prod}") {
			t.Errorf("%s keeps the placeholder", name)
		}
	}
}
