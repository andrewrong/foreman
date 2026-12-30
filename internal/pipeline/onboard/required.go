package onboard

import (
	"slices"

	"github.com/andrewrong/privguard"
)

// current is the results with a declared word list judged now, not at the last
// check (D-692): losing it holds the project at once and restoring it lifts the
// hold, with no restart. Only this project is affected.
func (st *obState) current(project string) []ObResult {
	if st.required == "" || privguard.StateOfTerms(st.required) == privguard.TermsFilled {
		return st.results
	}
	held := ObResult{ID: "OB-5", Status: ObFail, Actor: "owner 写入至少一个词",
		Detail: "设了 require_terms，但本项目敏感词表缺失、读不了或没有词：config/projects/" + project + ".terms.txt"}
	return append(slices.DeleteFunc(slices.Clone(st.results), func(r ObResult) bool { return r.ID == held.ID }), held)
}
