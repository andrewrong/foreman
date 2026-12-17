package prompts

import "strings"

// ProdCommand is one `foreman prod <project> <subcommand>` form. ProdCommands
// is the only list of them: the CLI usage line and the text every role is
// shown (coder, reviewer, intake, requirement windows) are rendered from it,
// so what the roles are told cannot drift from what the command supports (D-445).
type ProdCommand struct {
	Usage string // the subcommand and its arguments
	Help  string // one English line for the roles
}

// DefaultProdCommands lists the subcommands of foreman prod. Add a new
// subcommand here and every rendered rule set shows it.
func DefaultProdCommands() []ProdCommand {
	return []ProdCommand{
		{"list", "names of the services, databases and http targets you may use"},
		{"log <service> [--since 2h] [--grep RE] [--tail N]", "recent log lines of a service"},
		{`sql <db> "<SELECT>"`, "read-only query of a database"},
		{"http <service> [<path>] [--out <file>]", "GET only: the service's health URL, or <path> under its base (the path starts with `/` and may carry a query, e.g. `http api /items?x=y`; no absolute URLs, no `..`). Stdout is capped at 1 MiB; for a large page write it with `--out` into `$TMPDIR` (cap 16 MiB; stdout then shows only status, size and path) and extract the fields you need with jq or grep, never print the whole body"},
		{"shot <service> [<path>] [--width N] [--out <file>]", "screenshot of a registered http service page (foremand renders it in a headless browser outside your sandbox; read-only, nothing is clicked or submitted, only that loopback target and the same `<path>` rules as http). The PNG is saved under `$TMPDIR` (or `--out` inside `$TMPDIR`); default width 1280, `--width 390` is mobile. Stdout shows the HTTP status, the file path, the page's console errors and its failed requests, so you can look at the image and read the errors"},
		{"audit [--since 24h]", "what prod access was used"},
	}
}

func orDefault(cmds []ProdCommand) []ProdCommand {
	if cmds == nil {
		return DefaultProdCommands()
	}
	return cmds
}

// ProdUsage is the usage line of the foreman prod command; nil cmds means
// DefaultProdCommands.
func ProdUsage(cmds []ProdCommand) string {
	cmds = orDefault(cmds)
	parts := make([]string, len(cmds))
	for i, c := range cmds {
		parts[i] = c.Usage
	}
	return "usage: foreman prod [--as <name>] <project> " + strings.Join(parts, " | ")
}

// ProdHelp renders the foreman prod instructions for a role prompt; foreman is
// the command to run (already shell-quoted when it is a path).
func ProdHelp(foreman string, cmds []ProdCommand) string {
	var b strings.Builder
	b.WriteString("Live evidence (service logs, rows of a production database, a local service endpoint) is read with `" +
		foreman + " prod <project> <subcommand>`; it is read-only, GET only for http, and its output is capped:\n")
	for _, c := range orDefault(cmds) {
		b.WriteString("- `" + c.Usage + "`: " + c.Help + "\n")
	}
	b.WriteString("If `FOREMAN_PROD_UNAVAILABLE` is set, the command cannot work in this session: do not retry, say so. Never copy secrets into files, commits or your answer.\n")
	return b.String()
}
