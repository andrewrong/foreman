package onboard

import (
	"context"
	"slices"

	"github.com/andrewrong/privguard"
)

// current is the results with the word lists judged now, not at the last check:
// losing one holds the project at once and restoring it lifts the hold, with no
// restart. A declared project list holds only its project (D-692); lists the
// privacy gate cannot use hold every project they belong to, so that no
// requirement runs into the gate and hands off (D-708).
func (st *obState) current(project string) []ObResult {
	res := st.results
	if err := st.listsErr(); err != nil {
		res = replace(res, ObResult{ID: "OB-6", Status: ObFail, Actor: "owner 修复词表（修好后自动恢复）",
			Detail: "隐私闸门的词表不可用，暂停派发：" + err.Error()})
	}
	if st.required == "" || privguard.StateOfTerms(st.required) == privguard.TermsFilled {
		return res
	}
	return replace(res, ObResult{ID: "OB-5", Status: ObFail, Actor: "owner 写入至少一个词",
		Detail: "设了 require_terms，但本项目敏感词表缺失、读不了或没有词：config/projects/" + project + ".terms.txt"})
}

func replace(res []ObResult, with ObResult) []ObResult {
	return append(slices.DeleteFunc(slices.Clone(res), func(r ObResult) bool { return r.ID == with.ID }), with)
}

func (st *obState) listsErr() error {
	if st.lists == nil {
		return nil
	}
	return st.lists()
}

// tellLists leaves one note for the development window when the gate's lists
// break, however many projects that holds.
func (o *Onboarding) tellLists(ctx context.Context, t ObTarget, st *obState) {
	err := st.listsErr()
	o.mu.Lock()
	defer o.mu.Unlock()
	st.listsTold = err != nil
	if err == nil {
		delete(o.listsTold, t.Project)
		return
	}
	first := len(o.listsTold) == 0
	if o.listsTold == nil {
		o.listsTold = map[string]bool{}
	}
	o.listsTold[t.Project] = true
	if first && t.NotifyMain != nil {
		t.NotifyMain(ctx, "隐私闸门的词表不可用，受影响的项目已暂停派发（看 foreman status）："+err.Error()+
			"。请让 owner 修复该文件；修好后自动恢复，处理完 foreman note done 本条。")
	}
}
