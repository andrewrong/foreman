package kit

func OkFiles() map[string]string {
	return map[string]string{"sum.go": SumGo, "sum_test.go": SumTst}
}

// Finish ticks until every step is done.
func (s *Scenario) Finish() {
	s.T.Helper()
	s.Until(80, "all steps done", s.AllDone)
}
