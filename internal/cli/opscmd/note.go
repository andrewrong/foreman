package opscmd

import (
	"context"
	"errors"
	"fmt"
	"github.com/andrewrong/foreman/internal/cli/clicore"
	"io"
	"os"
	"strconv"
	"strings"

	"github.com/andrewrong/foreman/internal/api/client"
	"github.com/andrewrong/foreman/internal/api/server"
	"github.com/andrewrong/foreman/internal/notify/ask"
	"github.com/andrewrong/foreman/internal/notify/note"
)

const noteUsage = "usage: foreman note [--ask Q-id] <text> | note add [--ask Q-id] <text> | note --decide <question> [--option id=label]... | note list | note done <id>"

// Note is `foreman note` (D-378): a window leaves a note for the main window
// while it is closed, main lists the open ones and marks them done. It goes
// through foremand's socket, like foreman asks, so a requirement window needs
// nothing beyond FOREMAN_HOME.
func Note(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintln(stderr, noteUsage)
		return 2
	}
	switch args[0] {
	case "list":
		if len(args) != 1 {
			fmt.Fprintln(stderr, noteUsage)
			return 2
		}
		return clicore.RunSocket("note list", func(ctx context.Context, socket string) (string, error) {
			out, err := client.NoteList(ctx, socket)
			if err == nil && out == "" {
				out = "没有未处理的留言"
			}
			return out, err
		}, stdout, stderr)
	case "done":
		id, err := strconv.ParseInt(strings.TrimPrefix(strings.Join(args[1:], ""), "#"), 10, 64)
		if len(args) != 2 || err != nil || id <= 0 {
			fmt.Fprintln(stderr, noteUsage)
			return 2
		}
		return clicore.RunSocket("note done", func(ctx context.Context, socket string) (string, error) {
			return client.NoteDone(ctx, socket, id)
		}, stdout, stderr)
	case "add":
		args = args[1:]
	}
	f, err := note.ParseArgs(args)
	switch {
	case errors.Is(err, note.ErrHelp):
		fmt.Fprintln(stdout, noteUsage)
		return 0
	case err != nil:
		if !errors.Is(err, note.ErrUsage) {
			fmt.Fprintln(stderr, "foreman note --option:", err)
		}
		fmt.Fprintln(stderr, noteUsage)
		return 2
	}
	from := os.Getenv("FOREMAN_CALLER")
	if from == "" {
		from = os.Getenv("FOREMAN_ROLE")
	}
	if f.Decide {
		return clicore.RunSocket("note --decide", func(ctx context.Context, socket string) (string, error) {
			return client.NoteAsk(ctx, socket, from, f.Text, serverOptions(f.Options))
		}, stdout, stderr)
	}
	return clicore.RunSocket("note", func(ctx context.Context, socket string) (string, error) {
		return client.NoteAdd(ctx, socket, from, f.Text, f.AskID)
	}, stdout, stderr)
}

// serverOptions is the wire form of a decision's options.
func serverOptions(opts []ask.Option) []server.NoteOption {
	out := make([]server.NoteOption, 0, len(opts))
	for _, o := range opts {
		out = append(out, server.NoteOption{ID: o.ID, Label: o.Label})
	}
	return out
}
