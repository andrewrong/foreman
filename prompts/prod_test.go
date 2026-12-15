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

// D-448: the single source tells roles about --out and to extract with jq or
// grep from a file in $TMPDIR instead of printing a large body.
// test:prod-usage-shows-out
func TestProdUsageShowsOut(t *testing.T) {
	for name, text := range map[string]string{"usage": ProdUsage(nil), "coder": Role("coder"), "reviewer": Role("reviewer"), "intake": Role("intake")} {
		if !strings.Contains(text, "--out <file>") {
			t.Errorf("%s does not show --out:\n%s", name, text)
		}
	}
	help := ProdHelp("foreman", nil)
	for _, want := range []string{"$TMPDIR", "jq", "grep"} {
		if !strings.Contains(help, want) {
			t.Errorf("help lacks %q", want)
		}
	}
}
