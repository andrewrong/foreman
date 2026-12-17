// Package tools implements the foreman prod broker (D-335): list, log, sql,
// http, shot (D-503) and audit over one project's declared services and databases, with
// caller identity, masking and an audit row per call.
package tools

import (
	"context"
	"errors"
	"fmt"
	"regexp"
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
	// Keeper gives the log targets of a project's services in keeper's
	// services.toml (D-473); for KeeperProject, every service.
	Keeper func(project string) []KeeperLog
	Audit  *audit.Store
	Clock  clock.Clock
	// Notice queues one owner notice (kind outside the Telegram pushed ones).
	Notice func(ctx context.Context, subject, text string) error
	// SQL runs one statement; nil means sqlx.Run.
	SQL     func(ctx context.Context, spec sqlx.Spec, stmt string) (sqlx.Result, error)
	Secrets secrets.Checker
	// Own are secret values foreman itself holds, masked as exact values.
	Own []string
	// Exec runs the docker binary for container logs (D-432); nil runs the
	// real one.
	Exec func(ctx context.Context, name string, args ...string) ([]byte, error)
	// Zone reads zone-less log timestamps; nil means the daemon's local zone.
	Zone *time.Location
	// Shot loads one page in a headless browser (D-503); nil runs the real one
	// found through BrowserPath, then BrowserCache's ms-playwright, then PATH.
	Shot         func(ctx context.Context, spec ShotSpec) (ShotResult, error)
	BrowserPath  string // explicit browser binary (FOREMAN_BROWSER)
	BrowserCache string // user cache dir holding ms-playwright
	// UserNSRefused says the host will not let the browser build its own
	// sandbox; nil reads the Linux sysctls (D-503).
	UserNSRefused func() bool
}

// KeeperProject is the pseudo-project of services that belong to no project
// (an external program such as ollama, D-357): foreman prod keeper log <name>.
const KeeperProject = "keeper"

// KeeperLog is where a keeper service's log is read (D-473): Path is the file
// keeper writes for a host or external service; Docker marks a service that
// has no file and is read with docker logs.
type KeeperLog struct {
	Name, Path string
	Docker     bool
}

// Request is one broker call.
type Request struct {
	Project string
	Tool    string // list | log | sql | http | shot | audit
	Target  string // service, database or http name
	Stmt    string
	Path    string // http only: GET path (with query) under the service base
	Width   int    // shot only: viewport width, 0 means 1280 (D-503)
	ToFile  bool   // http only: the caller writes the body to a file; cap 16 MiB (D-448)
	Since   string
	Grep    string
	Tail    int
	Run     string // run id the session socket names (D-337); wins over As
	As      string // window caller name
}

// Denied is a refusal; Reason is the audit reason code.
type Denied struct{ Reason, Msg string }

func (d *Denied) Error() string { return "denied (" + d.Reason + "): " + d.Msg }

// Broker serves Requests.
type Broker struct {
	Deps
	seq atomic.Int64
	// noSandbox is set once the browser is known to need --no-sandbox here.
	noSandbox atomic.Bool
}

// New builds a Broker.
func New(d Deps) *Broker {
	if d.SQL == nil {
		d.SQL = sqlx.Run
	}
	return &Broker{Deps: d}
}

var nameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,31}$`)

type caller struct {
	id  string
	run bool
}

func (b *Broker) identify(r Request) (caller, error) {
	if r.Run != "" {
		return caller{id: "run:" + r.Run, run: true}, nil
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
	png    []byte // shot only: the image, added to the reply after masking
}

// Do runs one request and records one audit row, whatever the result.
func (b *Broker) Do(ctx context.Context, r Request) (string, error) {
	start := b.Clock.Now()
	p, ok := b.Project(r.Project)
	if !ok && r.Project == KeeperProject {
		p, ok = &schema.Project{}, true
	}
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
	if out.png != nil && err == nil {
		text = FormatShotReply(ShotReply{Text: text, PNG: out.png})
	}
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
		return b.log(ctx, p, r)
	case "sql":
		return b.sql(ctx, p, r, c)
	case "http":
		return b.http(ctx, p, r)
	case "shot":
		return b.shot(ctx, p, r)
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
	case errors.Is(err, ErrNoBrowser):
		return "error", "no-browser"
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
