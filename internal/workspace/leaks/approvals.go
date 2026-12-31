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
)

type question struct {
	Project string
	Marks   []Mark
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
// project. Without a store nothing is approved.
func (s *MarkStore) approved(ctx context.Context, project string, m Mark) (bool, error) {
	if s == nil {
		return false, nil
	}
	v, err := s.get(ctx, markOKKey+project+"/"+m.Rule+"/"+m.Hash)
	return v != "", err
}

// ask keeps what the owner is asked about reqID.
func (s *MarkStore) ask(ctx context.Context, reqID, project string, marks []Mark) error {
	v, err := json.Marshal(question{project, marks})
	if err != nil {
		return err
	}
	return s.put(ctx, map[string]string{markAskKey + reqID: string(v)})
}

// Approve lets through exactly what the owner was last asked about reqID. It is
// called for his own answer only.
func (s *MarkStore) Approve(ctx context.Context, reqID string) error {
	v, err := s.get(ctx, markAskKey+reqID)
	if err != nil {
		return err
	}
	var q question
	if v == "" || json.Unmarshal([]byte(v), &q) != nil {
		return fmt.Errorf("no allow-mark question of %s to approve", reqID)
	}
	ok := map[string]string{}
	for _, m := range q.Marks {
		ok[markOKKey+q.Project+"/"+m.Rule+"/"+m.Hash] = fmt.Sprintf("%s 第 %d 行（%s，需求 %s）", m.File, m.Line, m.Kind, reqID)
	}
	return s.put(ctx, ok)
}

// Revoke takes back whatever Approve let through for the question last asked
// about reqID: an approval whose transition failed must not outlive "it is
// real". Without such a question it does nothing.
func (s *MarkStore) Revoke(ctx context.Context, reqID string) error {
	v, err := s.get(ctx, markAskKey+reqID)
	var q question
	if err != nil || v == "" || json.Unmarshal([]byte(v), &q) != nil {
		return err
	}
	return s.DB.Write(ctx, func(tx *sql.Tx) error {
		for _, m := range q.Marks {
			if _, err := tx.ExecContext(ctx, `DELETE FROM meta WHERE key = ?`, markOKKey+q.Project+"/"+m.Rule+"/"+m.Hash); err != nil {
				return err
			}
		}
		return nil
	})
}

// Listing is what the owner let through in project, one line each.
func (s *MarkStore) Listing(project string) []string {
	var out []string
	prefix := markOKKey + project + "/"
	_ = s.DB.Read(context.Background(), func(tx *sql.Tx) error {
		rows, err := tx.Query(`SELECT value FROM meta WHERE substr(key, 1, ?) = ? ORDER BY value`, len(prefix), prefix)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var v string
			if err := rows.Scan(&v); err != nil {
				return err
			}
			out = append(out, v)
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
	for _, f := range strict {
		if !slices.ContainsFunc(found, func(o privguard.Finding) bool {
			return o.Rule == f.Rule && o.Kind == f.Kind && o.Line == f.Line && o.File == f.File
		}) {
			found = append(found, f)
		}
	}
	for _, f := range found {
		path, line, ok := Line(ctx, dir, f)
		switch {
		case f.Rule == "gitleaks":
			path, line, ok = GitleaksMarked(ctx, dir, f)
		case !slices.Contains(strict, f):
			ok = false
		}
		f.File = mask(f.File)
		if !ok {
			out, only = append(out, f), false
			continue
		}
		m := Mark{Rule: Name(f), Kind: f.Kind, File: mask(path), Line: f.Line,
			Hash: fmt.Sprintf("%x", sha256.Sum256([]byte(line)))}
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

// lineKinds is one line per marked file line, with its kinds.
func lineKinds(marks []Mark) []string {
	var at []string
	kinds := map[string][]string{}
	for _, m := range marks {
		k := fmt.Sprintf("- %s 第 %d 行", m.File, m.Line)
		if kinds[k] == nil {
			at = append(at, k)
		}
		if !slices.Contains(kinds[k], m.Kind) {
			kinds[k] = append(kinds[k], m.Kind)
		}
	}
	for i, k := range at {
		at[i] = k + "（类型：" + strings.Join(kinds[k], "、") + "）"
	}
	return at
}

// Places is one line per marked file line: file, line and kinds.
func (m *MarkedRefusal) Places() []string { return lineKinds(m.Marks) }

// What one question may hold, so that all of it is on the owner's screen: the
// sender cuts a long message, and the machine a long detail at 1500 runes.
const (
	maxPlaces        = 10
	maxQuestionRunes = 1400
)

// Settle keeps the owner's question about refused's marks and returns it, with
// whether it can offer the approval; "" when the refusal holds anything else, which
// goes back to the coder. A question that cannot show every place offers no
// approval and keeps nothing to approve. Whether the coder has had its round is
// the state machine's to say. A nil store never asks.
func (s *MarkStore) Settle(ctx context.Context, project, reqID string, refused *MarkedRefusal) (question string, offered bool, err error) {
	if s == nil || !refused.Only {
		return "", false, nil
	}
	places := refused.Places()
	head := fmt.Sprintf("项目 %s 的需求 %s：新加的放行标记盖着疑似密钥或隐私内容，coder 返工一轮后还在", project, reqID)
	q := head + "：\n" + strings.Join(places, "\n") + "\n这些是假数据可以放行，还是真的要删掉？放行只认这几处现在的全部内容，改动后会再问。"
	if len(places) <= maxPlaces && utf8.RuneCountInString(q) <= maxQuestionRunes {
		if err := s.ask(ctx, reqID, project, refused.Marks); err != nil {
			return "", false, err
		}
		return q, true, nil
	}
	if err := s.put(ctx, map[string]string{markAskKey + reqID: ""}); err != nil {
		return "", false, err
	}
	q = head + fmt.Sprintf("。标记处太多或太长（%d 处），一条消息列不全，所以不能放行：coder 必须减少标记处（最多 %d 处）。前几处：", len(places), maxPlaces)
	for _, p := range places {
		if utf8.RuneCountInString(q)+utf8.RuneCountInString(p)+1 > maxQuestionRunes {
			break
		}
		q += "\n" + p
	}
	return q, false, nil
}
