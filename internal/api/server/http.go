package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/store/sqlite"
)

// StatusPath is the route of the status snapshot.
const StatusPath = "/v1/status"

// Routes of the commands (D-110 3). Resume and Cancel take a Command body.
const (
	ResumePath    = "/v1/resume"
	CancelPath    = "/v1/cancel"
	ResumeAllPath = "/v1/resume-all"
	ReqAddPath    = "/v1/req-add"      // D-124 ②: body AddCommand
	OnboardPath   = "/v1/onboard"      // OB-4..OB-8 now: body Command with Project
	ReqAfterPath  = "/v1/req-after"    // D-188: body AfterCommand
	ReqPrioPath   = "/v1/req-priority" // D-187: body PriorityCommand
	AnswerPath    = "/v1/answer"       // D-281: body AnswerCommand
	AsksPath      = "/v1/asks"         // D-281: lists the open asks, body Command is ignored
)

// AfterCommand is the body of a POST to ReqAfterPath: prerequisites to add to
// ("add") or take off ("rm") an existing requirement.
type AfterCommand struct {
	Op    string   `json:"op"`
	Req   string   `json:"req"`
	After []string `json:"after"`
}

// AnswerCommand is the body of a POST to AnswerPath: one option of one ask.
type AnswerCommand struct {
	Ask    string `json:"ask"`
	Option string `json:"option"`
	// By is the window that answers in the owner's name ("" is the owner) and
	// Reason what it gives for the choice (D-387).
	By     string `json:"by,omitempty"`
	Reason string `json:"reason,omitempty"`
}

// PriorityCommand is the body of a POST to ReqPrioPath.
type PriorityCommand struct {
	Req      string `json:"req"`
	Priority string `json:"priority"`
}

// AddCommand is the body of a POST to ReqAddPath: a requirement of a
// tracking-only project, from a title alone.
type AddCommand struct {
	Project string `json:"project"`
	Title   string `json:"title"`
}

// Command is the body of a POST to ResumePath or CancelPath.
type Command struct {
	Req string `json:"req"`
	// Project is the project of an onboard command.
	Project string `json:"project,omitempty"`
	// Reason is the owner's guidance of a resume or continue (D-441).
	Reason string `json:"reason,omitempty"`
}

// RehearsePath is `foreman onboard rehearse` (D-425): body Command with Project.
const RehearsePath = "/v1/onboard-rehearse"

// L0TryPath is `foreman l0 try` (D-324): body TryCommand.
const L0TryPath = "/v1/l0-try"

// TryCommand is the body of a POST to L0TryPath.
type TryCommand struct {
	Project string   `json:"project"`
	Argv    []string `json:"argv"`
}

// Reply is the body of a successful command.
type Reply struct {
	Message string `json:"message"`
}

// SocketName is the socket file inside FOREMAN_HOME/db (D-095).
const SocketName = "foreman.sock"

// maxSocketPath is the longest unix socket path macOS accepts (sun_path is
// 104 bytes including the terminator).
const maxSocketPath = 103

// SocketPath is FOREMAN_HOME/db/foreman.sock. db/ is denyRead + denyWrite for
// sandboxed sessions and mode 0700, so the socket is not reachable from them.
func SocketPath(home string) string { return filepath.Join(home, "db", SocketName) }

// Source is what the daemon serves from.
type Source struct {
	Work  *sqlite.DB
	Clock clock.Clock
	Home  string
	// Startup returns the D-047 check lines of this start.
	Startup func() []string
	// Health returns the status lines of the projects whose health check
	// failed (D-104); nil when none.
	Health func() []string
	// Config returns the configuration lines of status (D-161): the revision
	// in force, a refused edit, files that wait for a restart; nil when the
	// daemon follows no config files.
	Config func() []string
	// Tools runs `foreman tools` (D-537): op is "list" or "set"; ToolsLine is the
	// tool versions line of status. Nil answers 501 and shows no line.
	Tools     func(ctx context.Context, op, tool, version string) (string, error)
	ToolsLine func() string
	// ToolVersions is the read-only project x tool table (D-560).
	ToolVersions ToolVersionsFunc
	// Privacy is the line of the daily privacy review (D-660); nil while off.
	Privacy func() []string
	// Gates is the last privacy gate run of every project (D-692).
	Gates func() []string
	// Jobs is each scheduled job's last run, result and next time (D-693).
	Jobs func() []string
	// Caches returns one line per project with the size of its warm cache
	// (D-385); nil when none is measured yet.
	Caches func() []string
	// Checkouts returns one line per project directory that was left behind
	// origin and why (D-565); nil when none.
	Checkouts func() []string
	// Issues returns the open foreman issues (D-105 1), Chinese lines; nil
	// when none.
	Issues func() []string
	// Breaker returns why the global circuit breaker is open (D-110 1), "" when
	// it is closed.
	Breaker func() string
	// QuotaPause returns when the usage-limit pause ends (D-173), the zero time
	// when dispatch is not paused by it; nil when the daemon has none.
	QuotaPause func() time.Time
	// Tier sets the model tier mode, "" for none, and returns the status line
	// of the mode, the tier in effect and the reason (D-651).
	Tier func(ctx context.Context, mode string) (string, error)
	// Resources returns the shared-resource levels and alerts (D-120 2); nil
	// when the daemon has none to show.
	Resources func(ctx context.Context) *Resources
	// Resume and Cancel answer a requirement's open hold ask with resume or
	// drop (D-110 3); ResumeAll closes the breaker. Each returns the line
	// to show the caller; an error is a refusal. A nil func answers 501.
	// Resume also carries the reason `foreman continue --reason` gave: guidance
	// for the requirement's next coder Run (D-441), "" when none.
	Resume    func(ctx context.Context, req, reason string) (string, error)
	Cancel    func(ctx context.Context, req string) (string, error)
	ResumeAll func(ctx context.Context) (string, error)
	// SyncNow is the web console's sync-now operation (D-506); nil answers 501.
	SyncNow SyncNowHook
	// WebOp runs the web console answer, cancel and resume (D-507); nil answers 501.
	WebOp WebOpHook
	// ReqAdd creates a requirement of a tracking-only project (D-124 ②) and
	// returns the line to show the caller; nil answers 501.
	ReqAdd func(ctx context.Context, project, title string) (string, error)
	// ReqAfter adds ("add") or removes ("rm") prerequisite requirements of an
	// existing one (D-188); nil answers 501. ReqPriority sets its priority (D-187).
	ReqAfter    func(ctx context.Context, op, req string, after []string) (string, error)
	ReqPriority func(ctx context.Context, req, priority string) (string, error)
	// Answer answers an open ask the way a Telegram tap does and Asks lists the
	// open ones (D-281); nil answers 501.
	Answer func(ctx context.Context, askID, option, by, reason string) (string, error)
	Asks   func(ctx context.Context) (string, error)
	// Onboard runs the onboarding privacy checks of a project now and returns
	// the report by OB id (D-127); nil answers 501. OnboardLines are the failed
	// or unconfirmed items shown by status.
	Onboard      func(ctx context.Context, project string) (string, error)
	OnboardLines func() []string
	// Rehearse runs the onboarding rehearsal of a project and returns the
	// report (D-425); nil answers 501.
	Rehearse func(ctx context.Context, project string) (string, error)
	// L0Try runs one candidate L0 command of a project on its default branch
	// head and returns the report (D-324); nil answers 501.
	L0Try func(ctx context.Context, project string, argv []string) (string, error)
	// Tracking lists the tracking-only projects: their requirements have no
	// steps, so their phase reads "tracking" instead of the derived one.
	Tracking func() []string
	// Keeper is what the keeper process calls (D-136); nil answers 501.
	Keeper *KeeperHooks
	// Prod is the production read/write broker (D-335); nil answers 501.
	Prod *ProdHooks
	// Notes is what windows use to leave notes for the main window (D-378); nil
	// answers 501.
	Notes *NoteHooks
	// WindowNote leaves a note in the mailbox of every requirement window of a
	// project and replies with their ids joined by "、" ("" when none). The
	// daemon writes it because a sandboxed window may not (D-421); nil answers 501.
	WindowNote func(ctx context.Context, project, from, text string) (string, error)
	// Logf, if set, receives refused quota batches (D-527).
	Logf func(format string, args ...any)
	// Quota merges a window's rate-limit readings into the model quota (D-521); nil
	// answers 501.
	Quota func(ctx context.Context, c QuotaCommand) error
	// WindowCap runs a capability for a sandboxed window with the daemon's own
	// credentials and returns its reply (D-426).
	WindowCap func(ctx context.Context, window, capability, arg, input string) (string, error)
	// Lifecycle answers keeper on the loopback listener (ServiceHandler) and
	// feeds the drain line of status (D-140); nil answers 501 there.
	Lifecycle *LifecycleHooks
	// Alive tells whether the process a Run recorded is still that session.
	Alive func(pid int, start string) bool
	// Repo returns a project's GitHub repository as "owner/name", "" when none
	// is configured; it only builds the PR links the web page shows (D-497).
	Repo func(project string) string
	// Loc decides "today" and "this week"; nil means time.Local.
	Loc *time.Location
}

// Snapshot builds the Status the daemon serves.
func (s Source) Snapshot(ctx context.Context) (Status, error) {
	loc := s.Loc
	if loc == nil {
		loc = time.Local
	}
	now := s.Clock.Now()
	st, err := Collect(ctx, s.Work, now, loc)
	if err != nil {
		return Status{}, err
	}
	st.ProbeSessions(s.Alive)
	s.linkPRs(st.Requirements)
	st.ProbeLaunch(s.Home)
	st.HeartbeatAt, err = ReadHeartbeat(s.Home)
	if err != nil {
		return Status{}, err
	}
	st.Daemon = DaemonUp
	if st.HeartbeatAt.IsZero() || now.Sub(st.HeartbeatAt) > HeartbeatStale {
		st.Daemon = DaemonStalled
	}
	st.StartupKnown = true
	if s.Startup != nil {
		st.Startup = s.Startup()
	}
	if s.Health != nil {
		st.Health = s.Health()
	}
	if s.Issues != nil {
		st.Issues = s.Issues()
	}
	if s.Config != nil {
		st.Config = s.Config()
	}
	if s.ToolsLine != nil {
		st.Tools = s.ToolsLine()
	}
	if s.Checkouts != nil {
		st.Checkouts = s.Checkouts()
	}
	if s.Privacy != nil {
		st.Privacy = s.Privacy()
	}
	if s.Gates != nil {
		st.Gates = s.Gates()
	}
	if s.Jobs != nil {
		st.Jobs = s.Jobs()
	}
	if s.Caches != nil {
		st.Caches = s.Caches()
	}
	if s.Breaker != nil {
		st.Breaker = s.Breaker()
	}
	if s.QuotaPause != nil {
		if t := s.QuotaPause(); !t.IsZero() {
			st.QuotaPauseUntil = &t
		}
	}
	if s.Tier != nil {
		line, err := s.Tier(ctx, "")
		if err != nil {
			return st, err
		}
		st.Tier = line
	}
	if s.Resources != nil {
		st.Resources = s.Resources(ctx)
	}
	if s.OnboardLines != nil {
		st.Onboarding = s.OnboardLines()
	}
	if s.Tracking != nil {
		markTracking(&st, s.Tracking())
	}
	if s.Lifecycle != nil {
		if d := s.Lifecycle.State(); d.Draining {
			st.Drain = &d
		}
	}
	return st, nil
}

// Handler is the API's http.Handler.
func (s Source) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET "+StatusPath, func(w http.ResponseWriter, r *http.Request) {
		st, err := s.Snapshot(r.Context())
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(st)
	})
	mux.HandleFunc("GET "+PRsPath, s.prsHandler)
	mux.HandleFunc("GET "+ToolVersionsPath, s.toolVersionsHandler)
	post := func(path string, do func(ctx context.Context, req string) (string, error)) {
		mux.HandleFunc("POST "+path, func(w http.ResponseWriter, r *http.Request) {
			if do == nil {
				http.Error(w, "not available", http.StatusNotImplemented)
				return
			}
			var c Command
			if r.ContentLength != 0 {
				if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&c); err != nil {
					http.Error(w, "bad request: "+err.Error(), http.StatusBadRequest)
					return
				}
			}
			msg, err := do(r.Context(), c.Req)
			if err != nil {
				http.Error(w, err.Error(), http.StatusConflict)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(Reply{Message: msg})
		})
	}
	jsonPost(mux, ReqAddPath, s.ReqAdd != nil, func(ctx context.Context, c AddCommand) (string, error) {
		return s.ReqAdd(ctx, c.Project, c.Title)
	})
	jsonPost(mux, ReqAfterPath, s.ReqAfter != nil, func(ctx context.Context, c AfterCommand) (string, error) {
		return s.ReqAfter(ctx, c.Op, c.Req, c.After)
	})
	jsonPost(mux, ReqPrioPath, s.ReqPriority != nil, func(ctx context.Context, c PriorityCommand) (string, error) {
		return s.ReqPriority(ctx, c.Req, c.Priority)
	})
	jsonPost(mux, AnswerPath, s.Answer != nil, func(ctx context.Context, c AnswerCommand) (string, error) {
		return s.Answer(ctx, c.Ask, c.Option, c.By, c.Reason)
	})
	jsonPost(mux, AsksPath, s.Asks != nil, func(ctx context.Context, _ Command) (string, error) { return s.Asks(ctx) })
	jsonPost(mux, OnboardPath, s.Onboard != nil, func(ctx context.Context, c Command) (string, error) {
		return s.Onboard(ctx, c.Project)
	})
	jsonPost(mux, RehearsePath, s.Rehearse != nil, func(ctx context.Context, c Command) (string, error) {
		return s.Rehearse(ctx, c.Project)
	})
	jsonPost(mux, L0TryPath, s.L0Try != nil, func(ctx context.Context, c TryCommand) (string, error) {
		return s.L0Try(ctx, c.Project, c.Argv)
	})
	s.mountPipeline(mux)
	s.mountKeeper(mux)
	s.mountProd(mux)
	s.mountNotes(mux)
	s.mountSyncNow(mux)
	s.mountTools(mux)
	s.mountWebOps(mux)
	s.mountWindowNote(mux)
	s.mountQuota(mux)
	s.mountTier(mux)
	s.mountWindowCap(mux)
	jsonPostLimit(mux, ResumePath, s.Resume != nil, 16<<10, func(ctx context.Context, c Command) (string, error) {
		return s.Resume(ctx, c.Req, c.Reason)
	})
	post(CancelPath, s.Cancel)
	var all func(ctx context.Context, _ string) (string, error)
	if s.ResumeAll != nil {
		all = func(ctx context.Context, _ string) (string, error) { return s.ResumeAll(ctx) }
	}
	post(ResumeAllPath, all)
	return mux
}

// jsonPost mounts a POST route whose body is one JSON command C (at most 4 KiB)
// and whose reply is {message}; a handler that is not wired answers 501, a bad
// body 400 and a refused command 409.
func jsonPost[C any](mux *http.ServeMux, path string, wired bool, do func(ctx context.Context, c C) (string, error)) {
	jsonPostLimit(mux, path, wired, 4096, do)
}

// jsonPostLimit is jsonPost with its own cap on the request body.
func jsonPostLimit[C any](mux *http.ServeMux, path string, wired bool, limit int64, do func(ctx context.Context, c C) (string, error)) {
	mux.HandleFunc("POST "+path, func(w http.ResponseWriter, r *http.Request) {
		if !wired {
			http.Error(w, "not available", http.StatusNotImplemented)
			return
		}
		var c C
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, limit)).Decode(&c); err != nil {
			http.Error(w, "bad request: "+err.Error(), http.StatusBadRequest)
			return
		}
		msg, err := do(r.Context(), c)
		if err != nil {
			http.Error(w, err.Error(), http.StatusConflict)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(Reply{Message: msg})
	})
}

// Listen binds the API socket under home with mode 0600. The caller holds
// the store directory lock, so a socket file left by a dead daemon is stale
// and is replaced.
func Listen(home string) (net.Listener, error) {
	path := SocketPath(home)
	if len(path) > maxSocketPath {
		return nil, fmt.Errorf("api socket path is %d bytes, over the %d limit: %s", len(path), maxSocketPath, path)
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	ln, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(path, 0o600); err != nil {
		_ = ln.Close()
		return nil, err
	}
	return ln, nil
}

// Serve serves h on ln until ctx is done, then shuts down and returns.
func Serve(ctx context.Context, ln net.Listener, h http.Handler) error {
	srv := &http.Server{Handler: h, ReadHeaderTimeout: 10 * time.Second}
	done := make(chan struct{})
	go func() {
		<-ctx.Done()
		sctx, cancel := clock.WithTimeout(context.Background(), clock.Real(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(sctx)
		close(done)
	}()
	err := srv.Serve(ln)
	if errors.Is(err, http.ErrServerClosed) {
		<-done
		return nil
	}
	return err
}
