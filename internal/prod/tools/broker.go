// Package tools implements the foreman prod broker (D-335): list, log, sql,
// http and audit over one project's declared services and databases, with
// caller identity, masking and an audit row per call.
package tools

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"sync"
	"sync/atomic"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/config/schema"
	"github.com/andrewrong/foreman/internal/privguard"
	"github.com/andrewrong/foreman/internal/prod/audit"
	"github.com/andrewrong/foreman/internal/prod/sqlx"
	"github.com/andrewrong/foreman/internal/secrets"
)

// Deps is everything the broker needs from the daemon. Notice, Health and SQL
// are injected so this package does not import keeper, notify or api (MD-12).
type Deps struct {
	Project func(name string) (*schema.Project, bool)
	// Health maps a project's service names to their health URLs.
	Health func(project string) map[string]string
	Audit  *audit.Store
	Clock  clock.Clock
	// Notice queues one owner notice (kind outside the Telegram pushed ones).
	Notice func(ctx context.Context, subject, text string) error
	// SQL runs one statement; nil means sqlx.Run.
	SQL     func(ctx context.Context, spec sqlx.Spec, stmt string) (sqlx.Result, error)
	Secrets secrets.Checker
	// Own are secret values foreman itself holds, masked as exact values.
	Own []string
}

// Request is one broker call.
type Request struct {
	Project    string
	Tool       string // list | log | sql | http | audit
	Target     string // service, database or http name
	Stmt       string
	Since      string
	Grep       string
	Tail       int
	Credential string // run credential; wins over As
	As         string // window caller name
}

// Denied is a refusal; Reason is the audit reason code.
type Denied struct{ Reason, Msg string }

func (d *Denied) Error() string { return "denied (" + d.Reason + "): " + d.Msg }

// Broker serves Requests.
type Broker struct {
	Deps
	mu    sync.Mutex
	creds map[string]string
	seq   atomic.Int64
}

// New builds a Broker.
func New(d Deps) *Broker {
	if d.SQL == nil {
		d.SQL = sqlx.Run
	}
	return &Broker{Deps: d, creds: map[string]string{}}
}

// Issue creates a run credential for runID; revoke invalidates it.
func (b *Broker) Issue(runID string) (string, func()) {
	var raw [24]byte
	_, _ = rand.Read(raw[:])
	cred := hex.EncodeToString(raw[:])
	b.mu.Lock()
	b.creds[cred] = runID
	b.mu.Unlock()
	return cred, func() {
		b.mu.Lock()
		delete(b.creds, cred)
		b.mu.Unlock()
	}
}

var nameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,31}$`)

type caller struct {
	id  string
	run bool
}

func (b *Broker) identify(r Request) (caller, error) {
	if r.Credential != "" {
		b.mu.Lock()
		id, ok := b.creds[r.Credential]
		b.mu.Unlock()
		if !ok {
			return caller{id: "unknown"}, &Denied{"bad-credential", "the run credential is not valid"}
		}
		return caller{id: "run:" + id, run: true}, nil
	}
	if !nameRe.MatchString(r.As) {
		return caller{id: "unknown"}, &Denied{"no-caller", "pass --as <name> (letters, digits, . _ -; at most 32)"}
	}
	return caller{id: "window:" + r.As}, nil
}

// outcome is what a tool produced, before masking.
type outcome struct {
	text   string
	digest string // audited argument form
	access string
	rows   int
	trunc  bool
}

// Do runs one request and records one audit row, whatever the result.
func (b *Broker) Do(ctx context.Context, r Request) (string, error) {
	start := b.Clock.Now()
	p, ok := b.Project(r.Project)
	if !ok {
		err := &Denied{"unknown-project", "unknown project " + r.Project}
		b.record(ctx, audit.Entry{Caller: "unknown", Project: r.Project, Tool: r.Tool, Target: r.Target}, start, outcome{}, err, 0)
		return "", err
	}
	c, err := b.identify(r)
	e := audit.Entry{Caller: c.id, Project: r.Project, Tool: r.Tool, Target: r.Target}
	if err != nil {
		b.record(ctx, e, start, outcome{}, err, 0)
		return "", err
	}
	m, err := b.masker(p)
	if err != nil {
		b.record(ctx, e, start, outcome{}, err, 0)
		return "", errors.New("masking is unavailable")
	}
	out, err := b.run(ctx, r, p, c)
	if out.digest != "" {
		out.digest, _ = m.Mask(out.digest)
	}
	if err != nil {
		msg, _ := m.Mask(err.Error())
		err = maskedErr{msg: msg, err: err}
		if d := (*Denied)(nil); errors.As(err, &d) {
			err = &Denied{d.Reason, msg}
		}
	}
	text, hits := b.mask(ctx, r, m, out.text)
	b.record(ctx, e, start, out, err, hits)
	return text, err
}

type maskedErr struct {
	msg string
	err error
}

func (e maskedErr) Error() string { return e.msg }
func (e maskedErr) Unwrap() error { return e.err }

func (b *Broker) run(ctx context.Context, r Request, p *schema.Project, c caller) (outcome, error) {
	switch r.Tool {
	case "list":
		return b.list(p, r, c), nil
	case "log":
		return b.log(p, r)
	case "sql":
		return b.sql(ctx, p, r, c)
	case "http":
		return b.http(ctx, p, r)
	case "audit":
		return b.auditTool(ctx, r)
	}
	return outcome{}, &Denied{"unknown-tool", "unknown tool " + r.Tool}
}

func (b *Broker) record(ctx context.Context, e audit.Entry, start time.Time, out outcome, err error, hits int) {
	e.TS = start
	e.ArgsDigest = out.digest
	e.Access = out.access
	e.Rows, e.Truncated, e.Redactions = out.rows, out.trunc, hits
	e.DurationMS = b.Clock.Now().Sub(start).Milliseconds()
	e.Result, e.Reason = classify(err)
	_ = b.Audit.Record(ctx, e)
}

func classify(err error) (result, reason string) {
	var d *Denied
	switch {
	case err == nil:
		return "ok", ""
	case errors.As(err, &d):
		return "denied", d.Reason
	case errors.Is(err, sqlx.ErrTimeout):
		return "timeout", "timeout"
	case errors.Is(err, sqlx.ErrRejected):
		return "error", "rejected"
	}
	return "error", "failed"
}

func (b *Broker) ownValues(p *schema.Project) []string {
	own := append([]string(nil), b.Own...)
	for _, db := range p.Databases {
		if db.DSNFrom == nil {
			continue
		}
		if s, err := b.Secrets.ReadEnvKey(db.DSNFrom.Dir, db.DSNFrom.File, db.DSNFrom.Key); err == nil {
			own = append(own, s.Reveal())
		}
	}
	return own
}

func (b *Broker) masker(p *schema.Project) (*privguard.Masker, error) {
	return privguard.NewMasker(b.ownValues(p))
}

// subject makes each leak notice unique so the queue does not collapse two.
func (b *Broker) subject(project, target string) string {
	return fmt.Sprintf("prod-leak/%s/%s/%d", project, target, b.seq.Add(1))
}
