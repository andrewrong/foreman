package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	"github.com/andrewrong/foreman/internal/api/client"
)

const noteUsage = "usage: foreman note [--ask Q-id] <text> | note add [--ask Q-id] <text> | note list | note done <id>"

// runNote is `foreman note` (D-378): a window leaves a note for the main window
// while it is closed, main lists the open ones and marks them done. It goes
// through foremand's socket, like foreman asks, so a requirement window needs
// nothing beyond FOREMAN_HOME.
func runNote(args []string, stdout, stderr io.Writer) int {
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
		return runSocket("note list", func(ctx context.Context, socket string) (string, error) {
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
		return runSocket("note done", func(ctx context.Context, socket string) (string, error) {
			return client.NoteDone(ctx, socket, id)
		}, stdout, stderr)
	case "add":
		args = args[1:]
	}
	// --ask Q-id puts that open ask's buttons on the owner's copy of the note (D-516).
	var askID string
	if len(args) > 0 && (args[0] == "--ask" || strings.HasPrefix(args[0], "--ask=")) {
		if v, ok := strings.CutPrefix(args[0], "--ask="); ok {
			askID, args = v, args[1:]
		} else if len(args) > 1 {
			askID, args = args[1], args[2:]
		}
		if askID = strings.TrimSpace(askID); askID == "" {
			fmt.Fprintln(stderr, noteUsage)
			return 2
		}
	}
	text := strings.TrimSpace(strings.Join(args, " "))
	if text == "" {
		fmt.Fprintln(stderr, noteUsage)
		return 2
	}
	from := os.Getenv("FOREMAN_CALLER")
	if from == "" {
		from = os.Getenv("FOREMAN_ROLE")
	}
	return runSocket("note", func(ctx context.Context, socket string) (string, error) {
		return client.NoteAdd(ctx, socket, from, text, askID)
	}, stdout, stderr)
}
