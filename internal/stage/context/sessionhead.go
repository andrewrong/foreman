package context

import (
	"github.com/andrewrong/foreman/internal/spec/model"
	"github.com/andrewrong/foreman/internal/workspace/integrate"
)

// HeadFail is the check_fail that hands a session HEAD off its requirement
// branch back to the coder (D-668). Head is the branch's commit, the one a
// later continue compares with.
func HeadFail(he *integrate.HeadError) model.Event {
	return model.Event{Name: model.EventCheckFail, Head: he.Tip, FailingTests: []string{"session-head"}, LogTail: he.Error()}
}
