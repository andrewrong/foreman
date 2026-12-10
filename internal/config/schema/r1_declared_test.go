package schema

import (
	"strings"
	"testing"
)

// D-365: access.r1_declared entries are hosts for the sandbox network
// allowlist: a bare host name or "*." plus a domain, never a URL, a port, a
// path or a catch-all wildcard.
func TestR1DeclaredHostValidation(t *testing.T) {
	const proj = "repo_path = \"/r\"\ngithub_repo = \"a/b\"\ndefault_branch = \"main\"\nl0 = [[\"go\", \"test\"]]\n"
	for _, h := range []string{"github.com", "release-assets.githubusercontent.com", "*.example.test", "dev-db"} {
		if err := ValidateFile("projects/p.toml", []byte(proj+"[access]\nr1_declared = [\""+h+"\"]\n")); err != nil {
			t.Errorf("host %q rejected: %v", h, err)
		}
	}
	for _, h := range []string{"", "*", "*.com", "**", "https://github.com", "github.com/x/y", "github.com" + ":" + "443", "a b", "-x.test", "x..test", "*.*.test", "x.*.test"} {
		err := ValidateFile("projects/p.toml", []byte(proj+"[access]\nr1_declared = [\"ok.test\", \""+h+"\"]\n"))
		if err == nil || !strings.Contains(err.Error(), "access.r1_declared[1]") || !strings.Contains(err.Error(), "host") {
			t.Errorf("host %q: err = %v, want an access.r1_declared[1] host error", h, err)
		}
	}
}
