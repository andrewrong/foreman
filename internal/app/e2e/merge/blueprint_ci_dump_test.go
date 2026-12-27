package merge

import (
	"fmt"
	"os"
	"strings"
	"testing"

	. "github.com/andrewrong/foreman/internal/app/e2e/kit"
)

// test:ci-log-go-dump-reaches-coder (D-645): a Go test that dumps a service log
// under its --- FAIL line reaches the repair coder's context.md, whole when it
// fits and cut in the middle when it does not.
func TestCiLogGoDumpReachesCoder(t *testing.T) {
	t.Parallel()
	dump, err := os.ReadFile("../../../stage/context/testdata/ci_go_dump.txt")
	if err != nil {
		t.Fatal(err)
	}
	long := "--- FAIL: TestReconnectResumesSchedule (60.00s)\n    reconnect_test.go:16: captured service log:\n"
	for i := 1; i <= 300; i++ {
		long += fmt.Sprintf("        service line %d\n", i)
	}
	long += "        deadlock: onReconnect holds s.mu\nFAIL\n"
	header := []string{"--- FAIL: TestReconnectResumesSchedule", "captured service log:", "deadlock: onReconnect holds s.mu"}
	for name, c := range map[string]struct {
		log  string
		want []string
	}{
		"fits": {string(dump), append([]string{"ok  bus handshake reply", "n=1 backoff", "n=20 backoff", "n=40 backoff", "sched/bus.go:88"}, header...)},
		"cut":  {long, append([]string{"service line 1\n", "service line 300\n", "lines omitted"}, header...)},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := NewScenario(t)
			failHead := ""
			s.Gh.Set(func() {
				s.Gh.Plan = func(head string, _ int) CiOutcome {
					if failHead == "" {
						failHead = head
					}
					if head == failHead {
						return CiOutcome{Conclusion: "failure", Log: c.log}
					}
					return CiOutcome{Conclusion: "success"}
				}
			})
			s.Q.Push("coder", CoderCommits("implement Sum", OkFiles()))
			s.Q.Push("coder", CoderCommits("repair CI", map[string]string{"notes.txt": "ci repaired\n"}))
			contexts := map[string]string{}
			collect := CollectContexts(s.F, contexts)
			s.Until(80, "done", func() bool { collect(); return s.AllDone() })
			coders := s.RunsOf("coder")
			if len(coders) != 2 {
				t.Fatalf("%d coder runs, want 2", len(coders))
			}
			prev := Sections(contexts[coders[1].ID])["Previous failure"]
			for _, want := range c.want {
				if !strings.Contains(prev, want) {
					t.Errorf("repair coder's Previous failure lacks %q:\n%s", want, prev)
				}
			}
		})
	}
}
