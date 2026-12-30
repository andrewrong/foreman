package privreview

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

// Obviously fake findings, as privguard prints them; the text after the
// category is what must never leave the review.
const (
	lineA = "a.md@1111111:1: account: MATCHEDTEXT [aaaa0001]\n"
	lineB = "b.md@2222222:2: person: MATCHEDTEXT [bbbb0002]\n"
	lineC = "c.md@3333333:3: contact: MATCHEDTEXT [cccc0003]\n"
)

// nextDay runs the following day's review, alpha answering with these lines.
func (r *rig) nextDay(lines ...string) {
	r.alpha(lines...)
	r.clk.Advance(24 * time.Hour)
	r.tick()
}

func (r *rig) alpha(lines ...string) {
	code := "0"
	if len(lines) > 0 {
		code = "1"
	}
	r.answer("alpha", code, strings.Join(lines, ""))
}

// newNote is the one note left since the last call, "" for none.
func (r *rig) newNote() string {
	r.t.Helper()
	if len(r.notes) > 1 {
		r.t.Fatalf("notes = %q", r.notes)
	}
	s := strings.Join(r.notes, "")
	r.notes = nil
	return s
}

func lacks(t *testing.T, got string, parts ...string) {
	t.Helper()
	for _, p := range parts {
		if strings.Contains(got, p) {
			t.Errorf("%q contains %q", got, p)
		}
	}
}

// test:privacy-review-notes-only-new (D-691)
func TestPrivacyReviewNotesOnlyNew(t *testing.T) {
	r := newRig(t, morning(10, 0))
	r.alpha(lineA, lineB)
	r.tick()
	want(t, r.newNote(), "新发现 2 处", "[aaaa0001]", "[bbbb0002]")
	want(t, r.status(), "发现 2 处（新增 2，此前已报仍未处理 0）")

	r.nextDay(lineA, lineB, lineC)
	got := r.newNote()
	want(t, got, "新发现 1 处", "[cccc0003]", "此前已报、仍未处理 2 处")
	lacks(t, got, "aaaa0001", "bbbb0002")
	want(t, r.status(), "发现 3 处（新增 1，此前已报仍未处理 2）")

	r.nextDay(lineA, lineB, lineC)
	if got := r.newNote(); got != "" {
		t.Errorf("nothing new, yet noted: %q", got)
	}
	want(t, r.status(), "发现 3 处（新增 0，此前已报仍未处理 3）")
}

// test:privacy-review-failed-run-keeps-known (D-691)
func TestPrivacyReviewFailedRunKeepsKnown(t *testing.T) {
	r := newRig(t, morning(10, 0))
	r.alpha(lineA)
	r.tick()
	r.newNote()

	r.answer("alpha", "2", "") // fails and prints nothing
	r.clk.Advance(24 * time.Hour)
	r.tick()
	want(t, r.newNote(), "退出码 2")

	// Partial on every attempt of the day: B is new, and stays new.
	r.answer("alpha", "4", lineB+"privguard review: not finished: 2 block(s) left; run it again to go on\n")
	r.clk.Advance(24 * time.Hour)
	for range maxAttempts {
		r.tick()
		r.clk.Advance(retryAfter)
	}
	got := r.newNote()
	want(t, got, "没有读完", "[bbbb0002]")
	lacks(t, got, "aaaa0001")

	r.nextDay(lineA, lineB)
	got = r.newNote()
	want(t, got, "新发现 1 处", "[bbbb0002]", "仍未处理 1 处")
	lacks(t, got, "aaaa0001")
}

// test:privacy-review-unwritten-note-stays-new (D-691): a note that could not
// be written told the owner nothing.
func TestPrivacyReviewUnwrittenNoteStaysNew(t *testing.T) {
	r := newRig(t, morning(10, 0))
	r.drop = errors.New("no room")
	r.alpha(lineA)
	r.tick()
	r.newNote()
	r.drop = nil
	r.nextDay(lineA)
	want(t, r.newNote(), "新发现 1 处", "[aaaa0001]")
}

// test:privacy-review-returning-finding-is-new (D-691)
func TestPrivacyReviewReturningFindingIsNew(t *testing.T) {
	r := newRig(t, morning(10, 0))
	r.alpha(lineA)
	r.tick()
	r.newNote()
	r.nextDay()
	if got := r.newNote(); got != "" {
		t.Errorf("clean day noted: %q", got)
	}
	r.nextDay(lineA)
	want(t, r.newNote(), "新发现 1 处", "[aaaa0001]")
}

// test:privacy-review-first-run-after-upgrade (D-691): the record the version
// before D-691 left has findings and no known set.
func TestPrivacyReviewFirstRunAfterUpgrade(t *testing.T) {
	r := newRig(t, morning(10, 0))
	old := `{"day":"2026-12-27","done":true,"repos":["alpha","beta"],"findings":["alpha a.md@1111111:1 account [aaaa0001]"]}`
	if err := r.db.Write(context.Background(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(context.Background(), `INSERT INTO meta (key,value) VALUES (?,?)`, metaKey, old)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	r.alpha(lineA, lineB)
	r.tick()
	want(t, r.newNote(), "新发现 2 处", "[aaaa0001]", "[bbbb0002]")
	r.nextDay(lineA, lineB)
	if got := r.newNote(); got != "" {
		t.Errorf("new only once: %q", got)
	}
}

// test:privacy-review-long-note-says-what-is-missing (D-691)
func TestPrivacyReviewLongNoteSaysWhatIsMissing(t *testing.T) {
	r := newRig(t, morning(10, 0))
	r.alpha(lineA)
	r.tick()
	r.newNote()
	lines := []string{lineA}
	for i := range 60 {
		lines = append(lines, fmt.Sprintf("n.md@4444444:%d: other: MATCHEDTEXT [dddd%04d]\n", i+1, i))
	}
	r.nextDay(lines...)
	all := r.newNote() // 60 new lines fit the daemon's limit of 2000 bytes only in part
	for limit := 200; limit <= 2000; limit += 37 {
		st, err := load(context.Background(), r.db)
		if err != nil {
			t.Fatal(err)
		}
		got := st.note(limit)
		listed := strings.Count(got, "\n- ")
		if len(got) > limit || listed >= 60 || !strings.HasSuffix(got, fmt.Sprintf("\n还有 %d 处未列出", 60-listed)) {
			t.Fatalf("limit %d: %d bytes, %d listed: %q", limit, len(got), listed, got)
		}
		want(t, got, "仍未处理 1 处")
	}
	if len(all) > 2000 || !strings.Contains(all, "处未列出") {
		t.Errorf("the daemon's note: %d bytes %q", len(all), all)
	}
}

// test:privacy-review-log-lists-every-finding (D-691)
func TestPrivacyReviewLogListsEveryFinding(t *testing.T) {
	r := newRig(t, morning(10, 0))
	r.alpha(lineA)
	r.tick()
	r.logs = nil
	r.nextDay(lineA, lineB, "old.md@5555555:7: no longer at HEAD; the history still holds it [eeee0005]\n")
	log := strings.Join(r.logs, "\n")
	want(t, log, "privacy review finding (old): alpha a.md@1111111:1 account [aaaa0001]",
		"privacy review finding (new): alpha b.md@2222222:2 person [bbbb0002]",
		"privacy review finding (new): alpha old.md@5555555:7 history [eeee0005]")
	lacks(t, log, "MATCHEDTEXT")
}
