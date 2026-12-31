package onboard

import (
	"context"
	"database/sql"
	"regexp"
	"slices"
	"time"

	"github.com/andrewrong/privguard"
)

// listFile is the list a gate error names.
var listFile = regexp.MustCompile(`config/\S+\.txt`)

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

// ListsBroken reports whether project waits for its word lists to be repaired.
func (o *Onboarding) ListsBroken(project string) bool {
	st := o.get(project)
	return st != nil && st.listsErr() != nil
}

// listsBrokenKey prefixes the meta rows that keep a breakage told across restarts.
const listsBrokenKey = "gate_lists_broken:"

// tellLists tells the owner and the development window once per breakage of a
// list file, however many projects it holds. The rows go when no checked project
// is held any more, so the next breakage is told again.
func (o *Onboarding) tellLists(ctx context.Context, t ObTarget, st *obState) {
	err := st.listsErr()
	o.mu.Lock()
	defer o.mu.Unlock()
	st.listsTold = err != nil
	if o.broken == nil {
		o.broken = map[string]bool{}
	}
	if err == nil {
		delete(o.broken, t.Project)
		if len(o.broken) == 0 {
			// a row left behind only costs one notice of the next breakage
			_ = o.DB.Write(ctx, func(tx *sql.Tx) error {
				_, derr := tx.ExecContext(ctx, `DELETE FROM meta WHERE key LIKE ?`, listsBrokenKey+"%")
				return derr
			})
		}
		return
	}
	o.broken[t.Project] = true
	file := listFile.FindString(err.Error())
	at := o.Clock.Now().UTC().Format(time.RFC3339Nano)
	var first int64
	werr := o.DB.Write(ctx, func(tx *sql.Tx) error {
		res, ierr := tx.ExecContext(ctx, `INSERT INTO meta (key, value) VALUES (?, ?) ON CONFLICT(key) DO NOTHING`, listsBrokenKey+file, at)
		if ierr != nil {
			return ierr
		}
		first, ierr = res.RowsAffected()
		return ierr
	})
	if werr == nil && first == 0 {
		return
	}
	who := "受影响的项目"
	if file == "config/sensitive-terms.txt" {
		who = "所有项目"
	}
	text := "隐私词表不可用：" + file + "。" + who + "暂停并等待，修好这个文件后自动恢复，不需要其他操作。"
	if t.NotifyOwner != nil {
		t.NotifyOwner(ctx, file+" "+at, text)
	}
	if t.NotifyMain != nil {
		t.NotifyMain(ctx, text+"（owner 已收到同样的消息；详情看 foreman status，处理完 foreman note done 本条。）")
	}
}
