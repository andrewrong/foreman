package model

import "strings"

// isNodeManager: the node package managers whose install a checking-stage
// acceptance command must not run (D-531): there node_modules is linked to a
// shared read-only tree (D-180).
func isNodeManager(w string) bool { return w == "pnpm" || w == "npm" || w == "yarn" }

// isNodeInstallVerb: the subcommands that write node_modules.
func isNodeInstallVerb(w string) bool { return w == "install" || w == "i" || w == "ci" || w == "add" }

// takesValue: manager options (before the subcommand) with a separate value,
// so the value is not mistaken for the subcommand.
func takesValue(w string) bool {
	switch w {
	case "--dir", "-C", "--prefix", "--cwd", "--filter", "-F", "--workspace", "-w", "--registry", "--cache", "--userconfig":
		return true
	}
	return false
}

// NodeInstallCommands are the simple commands of an acceptance line (D-531)
// that install node dependencies, such as `pnpm install`, `npm ci` or
// `pnpm --dir web add x`, each as "<manager> <subcommand>" in order of first
// use. The line is parsed as shell (D-451), so the words inside a quoted
// argument or the arguments of another program never match, and options and a
// leading `corepack` before the subcommand are skipped. A line that does not
// parse yields nothing (E-ACC.cmd_parse reports it).
func NodeInstallCommands(cmd string) []string {
	calls, err := ShellCalls(cmd, "acceptance")
	if err != nil {
		return nil
	}
	var out []string
	seen := map[string]bool{}
	for _, words := range calls { // a non-literal word is "": never a flag, verb or manager
		if words[0] == "corepack" {
			words = words[1:]
		}
		if len(words) == 0 || !isNodeManager(words[0]) {
			continue
		}
		for i := 1; i < len(words); i++ {
			w := words[i]
			if strings.HasPrefix(w, "-") {
				if takesValue(w) {
					i++
				}
				continue
			}
			if isNodeInstallVerb(w) {
				if c := words[0] + " " + w; !seen[c] {
					seen[c] = true
					out = append(out, c)
				}
			}
			break
		}
	}
	return out
}
