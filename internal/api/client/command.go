package client

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"time"

	"github.com/andrewrong/foreman/internal/api/server"
)

// ErrDaemonDown is returned by a command when no daemon answers on the
// socket: commands change state, so there is no read-only mode for them.
var ErrDaemonDown = errors.New("the daemon is not running (status is read-only); start foreman daemon first")

// NoteAdd leaves a note for the main window as from (D-378).
// askID names an open ask the note is about ("" for none, D-516).
func NoteAdd(ctx context.Context, socket, from, text, askID string) (string, error) {
	return post(ctx, socket, server.NoteAddPath, server.NoteAddCommand{From: from, Text: text, Ask: askID})
}

// NoteAsk files a decision note: the owner gets buttons for opts, and the answer
// comes back to the main window (D-528).
func NoteAsk(ctx context.Context, socket, from, question string, opts []server.NoteOption) (string, error) {
	return post(ctx, socket, server.NoteAskPath, server.NoteAskCommand{From: from, Question: question, Options: opts})
}

// WindowNote asks the daemon to leave text, signed from, in the mailbox of every
// requirement window of project; the reply lists their ids, "" when there are
// none (D-421). The daemon writes because a sandboxed window may not.
func WindowNote(ctx context.Context, socket, project, from, text string) (string, error) {
	return post(ctx, socket, server.WindowNotePath, server.WindowNoteCommand{Project: project, From: from, Text: text})
}

// Quota reports a window's rate-limit readings to the daemon, which merges them
// into the model quota (D-521).
func Quota(ctx context.Context, socket string, c server.QuotaCommand) error {
	_, err := post(ctx, socket, server.QuotaPath, c)
	return err
}

// Tier sets the model tier mode ("" for none) and returns its line (D-651).
func Tier(ctx context.Context, socket, mode string) (string, error) {
	return post(ctx, socket, server.TierPath, server.TierCommand{Mode: mode})
}

// NoteList returns the open notes, "" when there are none (D-378).
func NoteList(ctx context.Context, socket string) (string, error) {
	return post(ctx, socket, server.NoteListPath, server.Command{})
}

// NoteDone marks a note handled (D-378).
func NoteDone(ctx context.Context, socket string, id int64) (string, error) {
	return post(ctx, socket, server.NoteDonePath, server.NoteDoneCommand{ID: id})
}

// Resume answers the open hold ask of req with resume (D-110 3). A non-empty
// reason is the owner's guidance for the requirement's next coder Run (D-441).
func Resume(ctx context.Context, socket, req, reason string) (string, error) {
	return post(ctx, socket, server.ResumePath, server.Command{Req: req, Reason: reason})
}

// Cancel drops req: it answers its open hold ask with drop, or terminates it
// when it has none (D-110 3).
func Cancel(ctx context.Context, socket, req string) (string, error) {
	return post(ctx, socket, server.CancelPath, server.Command{Req: req})
}

// Answer answers the open ask askID with option, as a Telegram tap does (D-281).
// A window that answers in the owner's name gives its name as by and its reason
// (D-387); the owner's own answer leaves both empty.
func Answer(ctx context.Context, socket, askID, option, by, reason string) (string, error) {
	return post(ctx, socket, server.AnswerPath, server.AnswerCommand{Ask: askID, Option: option, By: by, Reason: reason})
}

// Asks lists the open asks (D-281).
func Asks(ctx context.Context, socket string) (string, error) {
	return post(ctx, socket, server.AsksPath, server.Command{})
}

// ResumeAll closes the global circuit breaker (D-110 1).
func ResumeAll(ctx context.Context, socket string) (string, error) {
	return post(ctx, socket, server.ResumeAllPath, server.Command{})
}

// AddRequirement creates a requirement of a tracking-only project from a title
// (D-124 ②) and returns the line the daemon answers with.
func AddRequirement(ctx context.Context, socket, project, title string) (string, error) {
	return post(ctx, socket, server.ReqAddPath, server.AddCommand{Project: project, Title: title})
}

// ReqAfter adds (op "add") or removes (op "rm") prerequisite requirements of req (D-188).
func ReqAfter(ctx context.Context, socket, op, req string, after []string) (string, error) {
	return post(ctx, socket, server.ReqAfterPath, server.AfterCommand{Op: op, Req: req, After: after})
}

// ReqPriority sets the priority of req (D-187).
func ReqPriority(ctx context.Context, socket, req, priority string) (string, error) {
	return post(ctx, socket, server.ReqPrioPath, server.PriorityCommand{Req: req, Priority: priority})
}

// Onboard runs the onboarding privacy checks of project now and returns the
// report by OB id (D-127).
func Onboard(ctx context.Context, socket, project string) (string, error) {
	return post(ctx, socket, server.OnboardPath, server.Command{Project: project})
}

// OnboardRehearse runs the onboarding rehearsal of project and returns the
// report (D-425). It waits as long as a health check can run.
func OnboardRehearse(ctx context.Context, socket, project string) (string, error) {
	return post(ctx, socket, server.RehearsePath, server.Command{Project: project})
}

// L0Try runs argv, a candidate L0 command, on project's default branch head in
// its check sandbox and returns the report (D-324). It waits as long as a
// health check can run.
func L0Try(ctx context.Context, socket, project string, argv []string) (string, error) {
	return post(ctx, socket, server.L0TryPath, server.TryCommand{Project: project, Argv: argv})
}

// Tools lists the central tool version table (op "list") or sets one tool's
// version (op "set") through the daemon (D-537).
func Tools(ctx context.Context, socket, op, tool, version string) (string, error) {
	return post(ctx, socket, server.ToolsPath, server.ToolsCommand{Op: op, Tool: tool, Version: version})
}

func post(ctx context.Context, socket, path string, body any) (string, error) {
	var r server.Reply
	if err := call(ctx, socket, http.MethodPost, path, body, &r); err != nil {
		return "", err
	}
	return r.Message, nil
}

// commandTimeout is how long a command waits for the daemon: 5 minutes; 30 for
// l0 try, which runs a whole health check (D-324), and for the onboarding
// rehearsal, alone or as part of onboard (D-643); 20 for a window capability.
func commandTimeout(path string) time.Duration {
	if path == server.WindowCapPath {
		return 20 * time.Minute // a capability call may run up to the 15 minute limit (D-426)
	}
	if path == server.L0TryPath || path == server.RehearsePath || path == server.OnboardPath {
		return 30 * time.Minute
	}
	return 5 * time.Minute
}

// call sends one request over the socket and decodes the JSON reply into out.
func call(ctx context.Context, socket, method, path string, body, out any) error {
	hc := &http.Client{Timeout: commandTimeout(path), Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", socket)
		},
	}}
	defer hc.CloseIdleConnections()
	var rd io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://foreman"+path, rd)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := hc.Do(req)
	if err != nil {
		var op *net.OpError
		if errors.As(err, &op) && op.Op == "dial" {
			return ErrDaemonDown
		}
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return fmt.Errorf("daemon refused (%s): %s", resp.Status, bytes.TrimSpace(msg))
	}
	if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
		return fmt.Errorf("decode reply: %w", err)
	}
	return nil
}

// WindowCap asks the daemon to run capability for window with input, such as a
// Agy prompt, and returns the reply (D-426).
func WindowCap(ctx context.Context, socket, window, capability, arg, input string) (string, error) {
	return post(ctx, socket, server.WindowCapPath, server.WindowCapCommand{Window: window, Capability: capability, Arg: arg, Input: input})
}
