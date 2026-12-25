package notice

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/notify/ask"
	"github.com/andrewrong/foreman/internal/pipeline/state"
	"github.com/andrewrong/foreman/internal/privguard"
	"github.com/andrewrong/foreman/internal/spec/model"
	"github.com/andrewrong/foreman/internal/store/sqlite"
)

// partSender stands in for the Telegram Notifier: a message is three parts,
// it resumes at the part the Pump says is delivered, reports each accepted
// part, and can be made to fail after a number of parts or for good.
type partSender struct {
	sentParts []string // "<text>#<part>" in wire order
	failAfter int      // fail transiently once this many parts of the current call went out; 0: never
	refuse    bool     // fail permanently
}

func (s *partSender) SendText(ctx context.Context, text privguard.Checked) error {
	return s.deliver(ctx, text.String())
}

func (s *partSender) SendAsk(ctx context.Context, a ask.Ask, text privguard.Checked, _ []privguard.Checked) error {
	return s.deliver(ctx, a.ID)
}

func (s *partSender) deliver(ctx context.Context, text string) error {
	if s.refuse {
		return ask.ErrPermanent
	}
	from, report := ask.ProgressFrom(ctx)
	for i := from; i < 3; i++ {
		if s.failAfter > 0 && i-from == s.failAfter {
			s.failAfter = 0
			return errors.New("bad gateway")
		}
		s.sentParts = append(s.sentParts, text+"#"+string(rune('1'+i)))
		report(i + 1)
	}
	return nil
}

// rig is a work.db on disk that a "restart" reopens, with a new Pump on it.
type rig struct {
	t   *testing.T
	dir string
	clk *clock.Fake
	st  *sqlite.Stores
}

func newRig(t *testing.T) *rig {
	r := &rig{t: t, dir: t.TempDir(), clk: clock.NewFake(time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC))}
	r.open()
	req := model.Requirement{ID: "R1", Kind: model.KindFeature, Source: model.SourceOwner, Priority: model.P2,
		SpecVersion: 1, Branch: "b", Size: model.SizeS}
	if err := state.InsertRequirement(context.Background(), r.st.Work, req); err != nil {
		t.Fatal(err)
	}
	return r
}

func (r *rig) open() {
	st, err := sqlite.Open(context.Background(), r.dir, r.clk)
	if err != nil {
		r.t.Fatal(err)
	}
	r.st = st
}

// restart closes the stores and opens them again, as a daemon restart does.
func (r *rig) restart() {
	if err := r.st.Close(); err != nil {
		r.t.Fatal(err)
	}
	r.open()
}

func (r *rig) pump(out ask.Sender) *ask.Pump {
	return &ask.Pump{Store: ask.Store{DB: r.st.Work, Clock: r.clk}, Out: out, Check: privguard.SecretsChecker{}, Clock: r.clk}
}

func (r *rig) exec(q string, args ...any) {
	r.t.Helper()
	err := r.st.Work.Write(context.Background(), func(tx *sql.Tx) error {
		_, err := tx.Exec(q, args...)
		return err
	})
	if err != nil {
		r.t.Fatal(err)
	}
}

func (r *rig) queueNotice(msg string) {
	r.exec(`INSERT INTO notify_queue (kind, req_id, subject, message, created_at) VALUES ('remind', 'R1', 'R1', ?, 't')`, msg)
}

func (r *rig) queueAsk() {
	r.exec(`INSERT INTO asks (id, req_id, h_item, subject, what, changes, checked, options, recommended, sent_at, deadline)
		VALUES ('Q-p-1', 'R1', 'H1', 'R1', 'w', 'c', 'k', '[{"id":"a","label":"a"},{"id":"b","label":"b"}]', 'a', 't', 't')`)
}

func (r *rig) tick(out ask.Sender) (int, error) {
	return r.pump(out).Tick(context.Background())
}

// A notice of three parts fails after the first; the retry, after a restart,
// sends parts 2 and 3 only, and the message is never sent twice.
func TestNotifyResumesAtNextPartAfterRestart(t *testing.T) {
	r := newRig(t)
	r.queueNotice("long")
	out := &partSender{failAfter: 1}
	if _, err := r.tick(out); err == nil {
		t.Fatal("a transient failure must be reported")
	}
	r.restart()
	if n, err := r.tick(out); n != 1 || err != nil {
		t.Fatalf("after restart: %d %v", n, err)
	}
	if n, _ := r.tick(out); n != 0 {
		t.Errorf("a delivered message was sent again")
	}
	want := []string{"remind: long (R1)#1", "remind: long (R1)#2", "remind: long (R1)#3"}
	if !slices.Equal(out.sentParts, want) {
		t.Errorf("parts on the wire = %v, want each of %v once", out.sentParts, want)
	}
}

// The same for an ask: its buttons are on the last part, so a resumed ask
// must still reach it, once.
func TestNotifyAskResumesAtNextPartAfterRestart(t *testing.T) {
	r := newRig(t)
	r.queueAsk()
	out := &partSender{failAfter: 2}
	if _, err := r.tick(out); err == nil {
		t.Fatal("a transient failure must be reported")
	}
	r.restart()
	if n, err := r.tick(out); n != 1 || err != nil {
		t.Fatalf("after restart: %d %v", n, err)
	}
	if n, _ := r.tick(out); n != 0 {
		t.Errorf("a delivered ask was sent again")
	}
	want := []string{"Q-p-1#1", "Q-p-1#2", "Q-p-1#3"}
	if !slices.Equal(out.sentParts, want) {
		t.Errorf("parts on the wire = %v, want each of %v once", out.sentParts, want)
	}
}

// A message Telegram refuses for good is marked in the queue: it is not tried
// again after a restart, and a later message still goes.
func TestNotifyPermanentFailureSurvivesRestart(t *testing.T) {
	r := newRig(t)
	r.queueNotice("refused")
	r.queueAsk()
	if n, err := r.tick(&partSender{refuse: true}); n != 0 || err != nil {
		t.Fatalf("a permanent failure is not a tick error: %d %v", n, err)
	}
	r.restart()
	r.queueNotice("fine")
	ok := &partSender{}
	if n, err := r.tick(ok); n != 1 || err != nil {
		t.Fatalf("after restart: %d %v", n, err)
	}
	want := []string{"remind: fine (R1)#1", "remind: fine (R1)#2", "remind: fine (R1)#3"}
	if !slices.Equal(ok.sentParts, want) {
		t.Errorf("the refused messages must stay skipped, only the new one goes: %v", ok.sentParts)
	}
}
