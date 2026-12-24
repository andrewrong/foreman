package opscmd

import (
	"context"
	"fmt"
	"github.com/andrewrong/foreman/internal/cli/clicore"
	"io"
	"os"
	"regexp"
	"strings"

	"github.com/andrewrong/foreman/internal/api/client"
	"github.com/andrewrong/foreman/internal/api/server"
)

const answerUsage = "usage: foreman answer <Q-id> <option-id> [--reason <text>]（窗口代 owner 回答时必须带 --reason）"

// askProject is the project of a Q-<project>-<n> id; the project may itself
// hold hyphens, so only the prefix and the last number are cut off.
var askProject = regexp.MustCompile(`^Q-(.+)-[0-9]+$`)

// Answer answers an open ask like a Telegram tap, runAsks lists them (D-281).
// A window that answers for the owner (FOREMAN_CALLER set) must give the
// reason; foreman records who answered and leaves the project's requirement
// window a note with the choice, the actor and the reason (D-387).
func Answer(args []string, stdout, stderr io.Writer) int {
	var pos []string
	reason := ""
	for i := 0; i < len(args); i++ {
		if args[i] == "--reason" && i+1 < len(args) {
			reason = strings.TrimSpace(args[i+1])
			i++
			continue
		}
		pos = append(pos, args[i])
	}
	if len(pos) != 2 || pos[0] == "" || pos[1] == "" {
		fmt.Fprintln(stderr, answerUsage)
		return 2
	}
	by := os.Getenv("FOREMAN_CALLER")
	if by != "" && reason == "" {
		fmt.Fprintln(stderr, "foreman answer: 窗口代 owner 回答必须说明理由，请加 --reason <text>；未回答")
		return 2
	}
	ask, option := pos[0], pos[1]
	var reply string
	code := clicore.RunSocket("answer", func(ctx context.Context, socket string) (string, error) {
		msg, err := client.Answer(ctx, socket, ask, option, by, reason)
		reply = msg
		return msg, err
	}, stdout, stderr)
	if code != 0 || by == "" {
		return code
	}
	tellProjectWindows(ask, option, by, reason, reply, stdout, stderr)
	return 0
}

// tellProjectWindows leaves the note; the answer already stands, so a failure
// here is reported but does not undo it.
func tellProjectWindows(ask, option, by, reason, reply string, stdout, stderr io.Writer) {
	m := askProject.FindStringSubmatch(ask)
	home, err := clicore.ForemanHome()
	if m == nil || err != nil {
		fmt.Fprintf(stderr, "foreman answer: 已回答，但无法确定要留言的需求窗口（%s）\n", ask)
		return
	}
	text := fmt.Sprintf("owner 的待答问题 %s 已由 %s 代为回答：选项 %s。\n理由：%s\n（%s）", ask, by, option, reason, reply)
	// The daemon writes the mailboxes: this process runs in the window's sandbox,
	// which may not write under FOREMAN_HOME (D-421).
	ids, err := client.WindowNote(context.Background(), server.SocketPath(home), m[1], by, text)
	switch {
	case err != nil:
		fmt.Fprintf(stderr, "foreman answer: 已回答，但留言失败：%v\n", err)
	case ids == "":
		fmt.Fprintf(stdout, "项目 %s 没有需求窗口，未留言\n", m[1])
	default:
		fmt.Fprintf(stdout, "已给需求窗口留言：%s\n", ids)
	}
}
