package recover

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
		Warm: map[string]bool{"go": true},
	}
}

func byID(rs []ObResult) map[string]ObResult {
	m := map[string]ObResult{}
	for _, r := range rs {
		m[r.ID] = r
	}
	return m
}

// The language items never fail a project (D-133: report only until every
// language has a profile) and say which language is the problem; the base L0 is
// only run on request.
func TestLangResultsReportWithoutBlocking(t *testing.T) {
	t.Parallel()
	f := langFacts()
	rs := byID(LangResults(f, false))
	if len(rs) != 4 {
		t.Fatalf("results %+v", rs)
	}
	for id, r := range rs {
		if r.Status == ObFail {
			t.Errorf("%s fails the project: %+v", id, r)
		}
	}
	if r := rs["OB-9"]; r.Status != ObWarn || !strings.Contains(r.Detail, "python 需要 uv") || strings.Contains(r.Detail, "go 需要") {
		t.Errorf("OB-9 %+v", r)
	}
	if r := rs["OB-12"]; r.Status != ObWarn || !strings.Contains(r.Detail, "go 已预热") || !strings.Contains(r.Detail, "python 未预热") {
		t.Errorf("OB-12 %+v", r)
	}
	if r := rs["OB-13"]; r.Status != ObUnchecked {
		t.Errorf("OB-13 without a base run: %+v", r)
	}
	if r := rs["OB-18"]; r.Status != ObPass || !strings.Contains(r.Detail, "go(.)") || !strings.Contains(r.Detail, "python(pyside)") {
		t.Errorf("OB-18 %+v", r)
	}

	f.Mise["uv"], f.Warm["python"], f.BaseRun = true, true, true
	f.Base = map[string]model.LangBase{"go": {OK: true, Detail: "ok"}, "python": {Detail: "uv run pytest"}}
	rs = byID(LangResults(f, false))
	if rs["OB-9"].Status != ObPass || rs["OB-12"].Status != ObPass {
		t.Errorf("declared and warm: %+v %+v", rs["OB-9"], rs["OB-12"])
	}
	if r := rs["OB-13"]; r.Status != ObWarn || !strings.Contains(r.Detail, "python 未通过：uv run pytest") || !strings.Contains(r.Detail, "go 通过") {
		t.Errorf("OB-13 %+v", r)
	}

	f.Det.NoProfile = []model.Unlisted{{Lang: "java", Files: 12, Manifest: true}}
	if r := byID(LangResults(f, true))["OB-18"]; r.Status != ObWarn || !strings.Contains(r.Detail, "java 12 个文件、有清单") || len(LangResults(f, true)) != 1 {
		t.Errorf("tracking-only gets OB-18 only, and java has no profile: %+v", r)
	}
}
