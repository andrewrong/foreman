package privguard

import (
	"regexp"
	"sort"
	"strings"
)

// secretScanTools are the names that mark a workflow as running a secret scan.
// The detection is deliberately simple (OB-7): the workflow text mentions one
// of them and triggers on a pull request or a push. It does not parse the
// workflow, so it cannot tell a disabled step from a live one.
func secretScanTools() []string {
	return []string{"gitleaks", "trufflehog", "detect-secrets", "git-secrets", "secret-scan", "secret scanning", "secretlint"}
}

var workflowTriggerRE = regexp.MustCompile(`(?m)^(?:[ \t]*["']?on["']?[ \t]*:.*\b(?:pull_request|pull_request_target|push)\b.*|[ \t]*-?[ \t]*(?:pull_request|pull_request_target|push)[ \t]*(?::.*)?)\r?$`)

// SecretScanWorkflows returns the names of the workflow files (name -> text)
// that run a secret scan on a pull request or a push, sorted. No result means
// the repository lacks the scan OB-7 requires.
func SecretScanWorkflows(files map[string]string) []string {
	var out []string
	for name, text := range files {
		low := strings.ToLower(text)
		scan := false
		for _, t := range secretScanTools() {
			if strings.Contains(low, t) {
				scan = true
				break
			}
		}
		if scan && workflowTriggerRE.MatchString(text) {
			out = append(out, name)
		}
	}
	sort.Strings(out)
	return out
}
