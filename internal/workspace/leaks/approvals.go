package leaks

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/andrewrong/privguard"
)

// metaDB is the part of global.db the approvals need.
type metaDB interface {
	Read(context.Context, func(*sql.Tx) error) error
	Write(context.Context, func(*sql.Tx) error) error
}

// Mark is one finding that only an allow mark would keep from the gate: the
// rule, a hash of all its lines and where it is. Never the lines or the value.
type Mark struct {
	Rule, Hash, File, Kind string
	Line                   int
	End                    int  `json:",omitempty"` // the last of several lines
	Spans                  bool `json:",omitempty"` // of a rule that can go on over several lines; never approved (D-721)
}

// MarkedRefusal is a refusal holding findings behind allow marks (D-709). Only
// means it holds nothing else, so the owner can settle it.
type MarkedRefusal struct {
	*privguard.Refusal
	Marks []Mark
	Only  bool
}

// Unwrap makes it a *privguard.Refusal to every caller.
func (m *MarkedRefusal) Unwrap() error { return m.Refusal }

// MarkStore keeps, in global.db meta, what the owner was asked and what he let
// through.
type MarkStore struct{ DB metaDB }

const (
	markOKKey  = "privacy.mark.ok."  // + project/rule/hash
	markAskKey = "privacy.mark.ask." // + requirement
	// markGivenKey keeps the question an answer approved, for Withdraw (D-720).
	markGivenKey = "privacy.mark.given." // + ask
)

// question is what the owner was asked. Full says that its text listed every
// content on its own, which earlier releases did not (D-720).
type question struct {
	Project string
	Marks   []Mark
	Full    bool
}

// keys are the approvals the question's contents have.
func (q question) keys() []string {
	out := make([]string, len(q.Marks))
	for i, m := range q.Marks {
		out[i] = markOKKey + q.Project + "/" + m.Rule + "/" + m.Hash
	}
	return out
}

func (s *MarkStore) get(ctx context.Context, key string) (v string, err error) {
	err = s.DB.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT value FROM meta WHERE key = ?`, key).Scan(&v)
	})
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return v, err
}

func (s *MarkStore) put(ctx context.Context, values map[string]string) error {
	return s.DB.Write(ctx, func(tx *sql.Tx) error {
		for k, v := range values {
			if _, err := tx.ExecContext(ctx, `INSERT INTO meta (key,value) VALUES (?,?) ON CONFLICT (key) DO UPDATE SET value = excluded.value`, k, v); err != nil {
				return err
			}
		}
		return nil
	})
}

// approved reports whether the owner let this line through for this rule in
// project. Without a store nothing is approved, nor is a kind that can go on
// over several lines, whatever an earlier release kept.
func (s *MarkStore) approved(ctx context.Context, project string, m Mark) (bool, error) {
	if s == nil || m.Spans {
		return false, nil
	}
	v, err := s.get(ctx, markOKKey+project+"/"+m.Rule+"/"+m.Hash)
	return v != "", err
}

// ask keeps what the owner is asked about reqID.
func (s *MarkStore) ask(ctx context.Context, reqID, project string, marks []Mark) error {
	v, err := json.Marshal(question{project, marks, true})
	if err != nil {
		return err
	}
	return s.put(ctx, map[string]string{markAskKey + reqID: string(v)})
}

// Approve lets through exactly what the owner was last asked about reqID. It is
// called for his own answer only, to askID. ErrOldQuestion approves nothing.
func (s *MarkStore) Approve(ctx context.Context, reqID, askID string) error {
	v, err := s.get(ctx, markAskKey+reqID)
	if err != nil {
		return err
	}
	var q question
	if v == "" || json.Unmarshal([]byte(v), &q) != nil {
		return fmt.Errorf("no allow-mark question of %s to approve", reqID)
	}
	if !q.Full || slices.ContainsFunc(q.Marks, func(m Mark) bool { return m.Spans || severalLines(m.Kind) }) {
		return ErrOldQuestion
	}
	ok := map[string]string{markGivenKey + askID: v}
	keys := q.keys()
	for i, at := range contents(q.Marks) {
		ok[keys[i]] = fmt.Sprintf("%s（%s，需求 %s）", at, q.Marks[i].Kind, reqID)
	}
	return s.put(ctx, ok)
}

// Revoke takes back whatever Approve let through for the question last asked
// about reqID: an approval whose transition failed must not outlive "it is
// real". Without such a question it does nothing.
func (s *MarkStore) Revoke(ctx context.Context, reqID string) error {
	_, err := s.takeBack(ctx, markAskKey+reqID)
	return err
}

// Withdraw takes back exactly what the answer to askID approved, however often
// it is called; ErrNotRecorded when that was not kept (D-720).
func (s *MarkStore) Withdraw(ctx context.Context, askID string) error {
	found, err := s.takeBack(ctx, markGivenKey+askID)
	if err == nil && !found {
		return ErrNotRecorded
	}
	return err
}

// takeBack deletes the approvals of the question kept under key.
func (s *MarkStore) takeBack(ctx context.Context, key string) (found bool, err error) {
	v, err := s.get(ctx, key)
	var q question
	if err != nil || v == "" || json.Unmarshal([]byte(v), &q) != nil {
		return false, err
	}
	return true, s.DB.Write(ctx, func(tx *sql.Tx) error {
		for _, k := range q.keys() {
			if _, err := tx.ExecContext(ctx, `DELETE FROM meta WHERE key = ?`, k); err != nil {
				return err
			}
		}
		return nil
	})
}

var (
	// ErrOldQuestion: the question may not have listed every content (D-720), or
	// offered an approval that is no longer given (D-721).
	ErrOldQuestion = errors.New("the allow-mark question was asked by an earlier release")
	// ErrNotRecorded: no record of what the answer approved (D-720).
	ErrNotRecorded = errors.New("no record of what this answer approved")
)

// Listing is what the owner let through in project, one line each.
func (s *MarkStore) Listing(project string) []string {
	var out []string
	prefix := markOKKey + project + "/"
	_ = s.DB.Read(context.Background(), func(tx *sql.Tx) error {
		rows, err := tx.Query(`SELECT key, value FROM meta WHERE substr(key, 1, ?) = ? ORDER BY value`, len(prefix), prefix)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var k, v string
			if err := rows.Scan(&k, &v); err != nil {
				return err
			}
			if rule := strings.Split(strings.TrimPrefix(k, prefix), "/"); len(rule) < 2 || !severalLines(rule[1]) { // else it counts for nothing (D-721)
				out = append(out, v)
			}
		}
		return rows.Err()
	})
	return slices.Compact(out)
}

// Sort sorts the gate's findings: found by the ordinary scanners, strict those
// of the pass that honours no mark (Marked). It returns nil, what the owner
// approved for project aside, or the refusal, its file names shown by mask.
func (s *MarkStore) Sort(ctx context.Context, project, dir string, found, strict []privguard.Finding, mask func(string) string) error {
	var out []privguard.Finding
	var marks []Mark
	only := true
	names := shownNames{mask: mask}
	for _, f := range strict {
		if !slices.ContainsFunc(found, func(o privguard.Finding) bool {
			return o.Rule == f.Rule && o.Kind == f.Kind && o.Line == f.Line && o.File == f.File
		}) {
			found = append(found, f)
		}
	}
	for _, f := range found {
		c, ok := Line(ctx, dir, f)
		if f.Rule == "gitleaks" {
			ok = ok && strings.Contains(c.Text, gitleaksMark) // else the projects' CI refuses it
		} else {
			ok = ok && slices.Contains(strict, f)
		}
		f.File = names.finding(f.File)
		if !ok {
			out, only = append(out, f), false
			continue
		}
		m := Mark{Rule: Name(f), Kind: f.Kind, File: names.file(c.Path), Line: f.Line, Spans: c.Spans,
			Hash: fmt.Sprintf("%x", sha256.Sum256([]byte(c.Text)))}
		if c.Last > f.Line {
			m.End = c.Last
		}
		yes, err := s.approved(ctx, project, m)
		if err != nil {
			return err
		}
		if !yes {
			out, marks = append(out, f), append(marks, m)
		}
	}
	switch {
	case len(out) == 0:
		return nil
	case len(marks) == 0:
		return &privguard.Refusal{Findings: out}
	}
	return &MarkedRefusal{Refusal: &privguard.Refusal{Findings: out}, Marks: marks, Only: only}
}

// contents says of every mark which content it is about: the file, the lines
// and, when the commits hold several contents there, which one (D-718). Marks
// have the same text exactly when they are about the same content of one place.
func contents(marks []Mark) []string {
	at := make([]string, len(marks))
	hashes := map[string][]string{} // by place, the contents found there
	for i, m := range marks {
		at[i] = fmt.Sprintf("%s 第 %d 行", m.File, m.Line)
		if m.End > m.Line {
			at[i] = fmt.Sprintf("%s 第 %d 到 %d 行", m.File, m.Line, m.End)
		}
		if !slices.Contains(hashes[at[i]], m.Hash) {
			hashes[at[i]] = append(hashes[at[i]], m.Hash)
		}
	}
	for i, m := range marks {
		if all := hashes[at[i]]; len(all) > 1 {
			at[i] += fmt.Sprintf("，同一位置有 %d 种不同的内容，这是第 %d 种", len(all), slices.Index(all, m.Hash)+1)
		}
	}
	return at
}

// lineKinds is one entry per marked content, with its kinds.
func lineKinds(marks []Mark) []string {
	var out []string
	kinds := map[string][]string{}
	for i, at := range contents(marks) {
		if kinds[at] == nil {
			out = append(out, at)
		}
		if !slices.Contains(kinds[at], marks[i].Kind) {
			kinds[at] = append(kinds[at], marks[i].Kind)
		}
	}
	for i, at := range out {
		out[i] = "- " + at + "（类型：" + strings.Join(kinds[at], "、") + "）"
	}
	return out
}

// Places is one entry per marked content: file, lines and kinds.
func (m *MarkedRefusal) Places() []string { return lineKinds(m.Marks) }

// What one question may hold, so that all of it is on the owner's screen: the
// sender cuts a long message, and the machine a long detail at 1500 runes.
const (
	maxPlaces        = 10
	maxQuestionRunes = 1400
)

// Settle keeps the owner's question about refused's marks and returns it, with
// whether it can offer the approval; "" when the refusal holds anything else, which
// goes back to the coder. A question that cannot show every content, or that is
// about a kind that can go on over several lines, offers no approval and keeps nothing to
// approve. Whether the coder has had its round is the state machine's to say. A
// nil store never asks.
func (s *MarkStore) Settle(ctx context.Context, project, reqID string, refused *MarkedRefusal) (question string, offered bool, err error) {
	if s == nil || !refused.Only {
		return "", false, nil
	}
	places := refused.Places()
	head := fmt.Sprintf("项目 %s 的需求 %s：新加的放行标记盖着疑似密钥或隐私内容，coder 返工一轮后还在", project, reqID)
	q := head + "：\n" + strings.Join(places, "\n") + "\n这些是假数据可以放行，还是真的要删掉？放行只认这几处现在的全部内容，改动后会再问。"
	if slices.ContainsFunc(refused.Marks, func(m Mark) bool { return m.Kind == reasonKind }) {
		q += "类型 " + reasonKind + " 是在 " + allowFile + " 里新登记的放行理由：同意登记就答放行，不同意就答是真的，由 coder 删掉。"
	}
	var spans []string
	for _, m := range refused.Marks {
		if m.Spans && !slices.Contains(spans, m.Kind) {
			spans = append(spans, m.Kind)
		}
	}
	if len(spans) == 0 && len(places) <= maxPlaces && utf8.RuneCountInString(q) <= maxQuestionRunes {
		if err := s.ask(ctx, reqID, project, refused.Marks); err != nil {
			return "", false, err
		}
		return q, true, nil
	}
	if err := s.put(ctx, map[string]string{markAskKey + reqID: ""}); err != nil {
		return "", false, err
	}
	if len(spans) > 0 {
		q = head + fmt.Sprintf("。类型 %s 的内容可以跨多行，看不准到哪里结束，所以不能放行，只能删掉：coder 必须删掉；测试要用就在运行时生成。共 %d 处：", strings.Join(spans, "、"), len(places))
	} else {
		q = head + fmt.Sprintf("。标记处太多或太长（%d 处，同一行的不同内容分开算），一条消息列不全，所以不能放行：coder 必须减少标记处（最多 %d 处）。前几处：", len(places), maxPlaces)
	}
	for _, p := range places {
		if utf8.RuneCountInString(q)+utf8.RuneCountInString(p)+1 > maxQuestionRunes {
			break
		}
		q += "\n" + p
	}
	return q, false, nil
}
