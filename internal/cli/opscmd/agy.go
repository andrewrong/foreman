package opscmd

import (
	"context"
	"fmt"
	"github.com/andrewrong/foreman/internal/cli/clicore"
	"io"
	"os"
	"strings"

	"github.com/andrewrong/foreman/internal/api/client"
)

const agyUsage = "usage: foreman agy [-m model] <prompt|->  (- reads the prompt from stdin)"

// Agy is `foreman agy` (D-426): a requirement window's sandbox cannot
// reach the Agy login, so foremand runs the call for it. The window is named
// by FOREMAN_ROLE; the reply is printed as is.
func Agy(args []string, stdout, stderr io.Writer) int {
	model := ""
	if len(args) >= 2 && args[0] == "-m" {
		model, args = args[1], args[2:]
	}
	prompt := strings.TrimSpace(strings.Join(args, " "))
	if prompt == "-" {
		raw, err := io.ReadAll(os.Stdin)
		if err != nil {
			fmt.Fprintf(stderr, "foreman agy: %v\n", err)
			return 1
		}
		prompt = strings.TrimSpace(string(raw))
	}
	if prompt == "" {
		fmt.Fprintln(stderr, agyUsage)
		return 2
	}
	win := os.Getenv("FOREMAN_ROLE")
	if win == "" {
		fmt.Fprintln(stderr, "foreman agy: 只能在需求窗口里用（环境变量 FOREMAN_ROLE 为空）")
		return 1
	}
	return clicore.RunSocket("agy", func(ctx context.Context, socket string) (string, error) {
		return client.WindowCap(ctx, socket, win, "agy", model, prompt)
	}, stdout, stderr)
}
