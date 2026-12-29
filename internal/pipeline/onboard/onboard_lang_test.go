package onboard

import (
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/spec/model"
)

func langFacts() LangFacts {
	return LangFacts{
		Head:     "0123456789abcdef",
		Det:      model.Detection{Roots: []model.Root{{Lang: "go", Dir: "."}, {Lang: "python", Dir: "pyside"}}},
		Profiles: []model.Profile{{Lang: "go", Tools: []string{"go"}}, {Lang: "python", Tools: []string{"uv"}}},
		HasMise:  true, Mise: map[string]bool{"go": true},
	}
}

func byID(rs []ObResult) map[string]ObResult {
	m := map[string]ObResult{}
	for _, r := range rs {
		m[r.ID] = r
	}
	return m
}

// The language items never fail a project (D-133): OB-9 names a declared tool
// that does not resolve, OB-18 the languages; a missing declaration is S1's.
func TestLangResultsReportWithoutBlocking(t *testing.T) {
	t.Parallel()
	f := langFacts()
	rs := byID(LangResults(f, false))
	if len(rs) != 2 || rs["OB-9"].Status != ObPass {
		t.Fatalf("results %+v", rs)
	}
	if r := rs["OB-18"]; r.Status != ObPass || !strings.Contains(r.Detail, "go(.)") || !strings.Contains(r.Detail, "python(pyside)") {
		t.Errorf("OB-18 %+v", r)
	}
	f.ToolchainErr = "go 9.9 is not installed"
	if r := byID(LangResults(f, false))["OB-9"]; r.Status != ObWarn || !strings.Contains(r.Detail, "go 9.9 is not installed") {
		t.Errorf("OB-9 %+v", r)
	}

	f.Det.NoProfile = []model.Unlisted{{Lang: "java", Files: 12, Manifest: true}}
	if r := byID(LangResults(f, true))["OB-18"]; r.Status != ObWarn || !strings.Contains(r.Detail, "java 12 个文件、有清单") || len(LangResults(f, true)) != 1 {
		t.Errorf("tracking-only gets OB-18 only, and java has no profile: %+v", r)
	}
}
