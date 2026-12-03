package api

import "testing"

const authorHead = `{"schema_version":1,"run_id":"R-1/S1/r1","role":"author","status":"ok","commits":["a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1"],"test_plan":`

func authorCtx() ResultContext {
	return ResultContext{RunID: "R-1/S1/r1", Role: RoleAuthor, Scope: "requirement", AcceptanceIDs: []string{"A1", "A2"}}
}

// D-245: the author's test plan is validated mechanically: every checklist item
// has at least one test, every test says where it lives and what it asserts, and
// no test name serves two items.
func TestResultAuthorTestPlan(t *testing.T) {
	t.Parallel()
	good := authorHead + `[{"item":"A1","tests":[{"name":"TestSumAdds","file":"sum_test.go","asserts":"Sum(1,2) is 3"}]},
		{"item":"A2","tests":[{"name":"TestSumNegative","file":"sum_test.go","asserts":"Sum(-1,1) is 0"}]}]}`
	r, err := ValidateResult([]byte(good), authorCtx())
	if err != nil {
		t.Fatal(err)
	}
	if len(r.TestPlan) != 2 || r.TestPlan[1].Tests[0].Name != "TestSumNegative" {
		t.Fatalf("test_plan not decoded: %+v", r.TestPlan)
	}
	one := `{"name":"TestA","file":"a_test.go","asserts":"x"}`
	two := `{"name":"TestB","file":"a_test.go","asserts":"x"}`
	cases := map[string]struct{ raw, want string }{
		"item without a plan entry": {authorHead + `[{"item":"A1","tests":[` + one + `]}]}`, "A2"},
		"item with no tests":        {authorHead + `[{"item":"A1","tests":[` + one + `]},{"item":"A2","tests":[]}]}`, "A2 has no test"},
		"unknown item":              {authorHead + `[{"item":"A1","tests":[` + one + `]},{"item":"A2","tests":[` + two + `]},{"item":"A9","tests":[{"name":"TestC","file":"a_test.go","asserts":"x"}]}]}`, "A9"},
		"duplicate test name":       {authorHead + `[{"item":"A1","tests":[` + one + `]},{"item":"A2","tests":[{"name":"TestA","file":"b_test.go","asserts":"y"}]}]}`, "TestA"},
		"test without file":         {authorHead + `[{"item":"A1","tests":[{"name":"TestA","asserts":"x"}]},{"item":"A2","tests":[` + two + `]}]}`, "file"},
		"test without assertion":    {authorHead + `[{"item":"A1","tests":[{"name":"TestA","file":"a_test.go"}]},{"item":"A2","tests":[` + two + `]}]}`, "asserts"},
		"no test_plan at all":       {`{"schema_version":1,"run_id":"R-1/S1/r1","role":"author","status":"ok","commits":["a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1"]}`, "test_plan"},
		"no commit":                 {`{"schema_version":1,"run_id":"R-1/S1/r1","role":"author","status":"ok","test_plan":[{"item":"A1","tests":[` + one + `]},{"item":"A2","tests":[` + two + `]}]}`, "commits"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) { wantProblem(t, c.raw, authorCtx(), c.want) })
	}
}
