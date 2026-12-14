package rehearse

import (
	"errors"
	"strings"
	"testing"
)

func TestRehearsalReportConclusionFirst(t *testing.T) {
	r := Report{Project: "demo", Steps: []Step{
		{Stage: StagePrepare, Name: "L0", OK: true},
		{Stage: StageTree, Name: "privguard", OK: false, Class: ClassProject, Detail: "doc/leak.md:1: abs-path"},
		{Stage: StageCI, Name: "ci", OK: false, Class: ClassForeman, Detail: "ci pending"},
	}}
	if r.Passed() {
		t.Fatal("report with failures must not pass")
	}
	txt := r.Text()
	first := strings.SplitN(txt, "\n", 2)[0]
	if !strings.Contains(first, "未通过") || !strings.Contains(first, "demo") {
		t.Fatalf("first line must be the conclusion: %q", first)
	}
	for _, want := range []string{"项目侧", "foreman 缺陷", "doc/leak.md:1", StageTree, StageCI} {
		if !strings.Contains(txt, want) {
			t.Errorf("report lacks %q:\n%s", want, txt)
		}
	}
	ok := Report{Project: "demo", Steps: []Step{{Stage: StagePrepare, OK: true}}}
	if !ok.Passed() || !strings.Contains(strings.SplitN(ok.Text(), "\n", 2)[0], "通过") {
		t.Fatalf("passing report: %q", ok.Text())
	}
}

func TestRehearsalCiStage(t *testing.T) {
	for state, want := range map[string]bool{"green": true, "pending": false, "failed": false, "none": false} {
		st := CIStage(state, nil, nil)
		if st.OK != want || st.Stage != StageCI {
			t.Errorf("%s: %+v", state, st)
		}
		if !want && !strings.Contains(st.Detail, state) {
			t.Errorf("%s: detail must name the state: %q", state, st.Detail)
		}
	}
	if st := CIStage("green", nil, []string{"setup-go missing go-version-file"}); st.OK || !strings.Contains(st.Detail, "setup-go") {
		t.Errorf("OB-20 finding must fail: %+v", st)
	}
	if st := CIStage("", errTest, nil); st.OK || st.Class != ClassForeman {
		t.Errorf("a forge error is foreman side: %+v", st)
	}
}

var errTest = errors.New("boom")
