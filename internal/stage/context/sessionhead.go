package context

import "github.com/andrewrong/foreman/internal/spec/model"

// HeadFail is the check_fail that hands a session HEAD off its requirement
// branch back to the coder (D-668). tip is the branch's commit, the one a later
// continue compares with; feedback is what the coder reads.
func HeadFail(tip, feedback string) model.Event {
	return model.Event{Name: model.EventCheckFail, Head: tip, FailingTests: []string{"session-head"}, LogTail: feedback}
}
