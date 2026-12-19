package toolwire

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/keeper/ownerask"
	"github.com/andrewrong/foreman/internal/notify/ask"
	"github.com/andrewrong/foreman/internal/pipeline/toolver"
	"github.com/andrewrong/foreman/internal/store/sqlite"
)

type askEnv struct {
	t     *testing.T
	clk   *clock.Fake
	store *toolver.Store
	book  ownerask.AskBook
	db    *sqlite.DB
	sent  []ask.Ask
	fail  error
	k     *Asker
}

func newAskEnv(t *testing.T) *askEnv {
	t.Helper()
	clk := clock.NewFake(time.Date(2026, 12, 19, 8, 0, 0, 0, time.UTC))
	stores, err := sqlite.Open(context.Background(), filepath.Join(t.TempDir(), "db"), clk)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { stores.Close() })
	e := &askEnv{t: t, clk: clk, store: toolver.NewStore(stores.Global, clk), db: stores.Global,
		book: ownerask.AskBook{Dir: filepath.Join(t.TempDir(), "asks")}}
	e.k = e.asker()
	return e
}

// asker is a new Asker over the same stores, as after a daemon restart.
func (e *askEnv) asker() *Asker {
	return &Asker{Store: e.store, Book: e.book, DB: e.db, Clock: e.clk,
		Send: func(_ context.Context, q ask.Ask) error {
			if e.fail != nil {
				return e.fail
			}
			e.sent = append(e.sent, q)
			return nil
		}}
}

func (e *askEnv) tick(k *Asker, projects ...string) {
	e.t.Helper()
	if err := k.Tick(context.Background(), projects); err != nil {
		e.t.Fatal(err)
	}
}

func (e *askEnv) following(p string) (follow, decided bool) {
	e.t.Helper()
	f, d, err := e.store.Following(p)
	if err != nil {
		e.t.Fatal(err)
	}
	return f, d
}

// test:toolwire-ask-once (D-537): a new project gets one ask to the owner, also
// across restarts and while it waits; a project that already has an answer (the
// migration's existing projects) is never asked.
func TestToolwireAskOnce(t *testing.T) {
	e := newAskEnv(t)
	if err := e.store.SetFollow("old", true); err != nil {
		t.Fatal(err)
	}
	e.tick(e.k, "old", "new")
	if len(e.sent) != 1 {
		t.Fatalf("%d asks sent, want 1 (only the new project)", len(e.sent))
	}
	q := e.sent[0]
	if !strings.Contains(q.What, "new") || strings.Contains(q.What, "old") {
		t.Errorf("ask text names the wrong project: %q", q.What)
	}
	if err := q.Validate(); err != nil {
		t.Fatalf("ask is not valid: %v", err)
	}
	if q.Recommended != "follow" || len(q.Options) != 2 || q.Options[0].ID != "follow" || q.Options[1].ID != "keep" {
		t.Errorf("options %+v recommended %q", q.Options, q.Recommended)
	}
	e.clk.Advance(time.Hour)
	e.tick(e.k, "old", "new")
	e.tick(e.asker(), "old", "new") // after a restart
	if len(e.sent) != 1 {
		t.Fatalf("asked again: %d sends", len(e.sent))
	}
	if _, decided := e.following("new"); decided {
		t.Fatal("undecided project was decided before the answer or 24 h")
	}
}

// test:toolwire-ask-default-follow (D-537): without an answer the project follows
// after 24 h (on the injected clock) and is never asked again.
func TestToolwireAskDefaultFollow(t *testing.T) {
	e := newAskEnv(t)
	e.tick(e.k, "new")
	e.clk.Advance(24*time.Hour - time.Minute)
	e.tick(e.asker(), "new")
	if _, decided := e.following("new"); decided {
		t.Fatal("decided before 24 h")
	}
	e.clk.Advance(time.Minute)
	e.tick(e.asker(), "new")
	if f, d := e.following("new"); !d || !f {
		t.Fatalf("follow=%v decided=%v after 24 h without an answer, want follow", f, d)
	}
	e.tick(e.asker(), "new")
	if len(e.sent) != 1 {
		t.Fatalf("%d asks sent", len(e.sent))
	}
}

// test:toolwire-ask-answer (D-537): the owner's tap (through the ask book, like
// the keeper's) is written with SetFollow, for either option, even after 24 h.
func TestToolwireAskAnswer(t *testing.T) {
	for _, tc := range []struct {
		option string
		follow bool
	}{{"follow", true}, {"keep", false}} {
		e := newAskEnv(t)
		e.tick(e.k, "new")
		id := e.sent[0].ID
		if _, err := e.book.Tap(context.Background(), id, tc.option); err != nil {
			t.Fatal(err)
		}
		e.clk.Advance(48 * time.Hour) // the answer wins over the default
		e.tick(e.asker(), "new")
		if f, d := e.following("new"); !d || f != tc.follow {
			t.Errorf("%s: follow=%v decided=%v, want follow=%v", tc.option, f, d, tc.follow)
		}
	}
}

// test:toolwire-ask-retry-send (D-537): an ask that could not be sent is sent at
// the next tick, and then only once; with notify off (no Send) nothing is sent
// and the default still applies.
func TestToolwireAskRetrySend(t *testing.T) {
	e := newAskEnv(t)
	e.fail = errors.New("telegram down")
	if err := e.k.Tick(context.Background(), []string{"new"}); err == nil {
		t.Fatal("a failed send is an error the status shows")
	}
	if len(e.sent) != 0 {
		t.Fatal("sent despite failure")
	}
	e.fail = nil
	e.tick(e.k, "new")
	e.tick(e.k, "new")
	if len(e.sent) != 1 {
		t.Fatalf("%d sends after the retry, want 1", len(e.sent))
	}
	off := newAskEnv(t)
	off.k.Send = nil
	off.tick(off.k, "new")
	off.clk.Advance(24 * time.Hour)
	off.tick(off.k, "new")
	if f, d := off.following("new"); !d || !f {
		t.Fatalf("notify off: follow=%v decided=%v", f, d)
	}
}
