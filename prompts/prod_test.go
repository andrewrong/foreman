package prompts

import (
	"strings"
	"testing"
)

// D-445, D-648: the CLI usage line and the text requirement windows are shown
// are rendered from ProdCommands, so a subcommand added there shows up in both.
// test:prod-usage-single-source
func TestProdUsageSingleSource(t *testing.T) {
	cmds := append(DefaultProdCommands(), ProdCommand{"frobnicate <thing>", "does a new read"})
	for name, text := range map[string]string{"usage": ProdUsage(cmds), "window": ProdHelp("foreman", cmds)} {
		for _, want := range []string{"frobnicate <thing>", "http <service> [<path>]", `sql <db> "<SELECT>"`, "log <service>"} {
			if !strings.Contains(text, want) {
				t.Errorf("%s does not show %q:\n%s", name, want, text)
			}
		}
	}
}

// D-448: the single source tells windows about --out and to extract with jq or
// grep from a file in $TMPDIR instead of printing a large body.
// test:prod-usage-shows-out
func TestProdUsageShowsOut(t *testing.T) {
	for name, text := range map[string]string{"usage": ProdUsage(nil), "window": ProdHelp("foreman", nil)} {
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
