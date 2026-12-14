package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/andrewrong/foreman/internal/api/client"
)

const geminiUsage = "usage: foreman gemini [-m model] <prompt|->  (- reads the prompt from stdin)"

// runGemini is `foreman gemini` (D-426): a requirement window's sandbox cannot
// reach the Gemini login, so foremand runs the call for it. The window is named
// by FOREMAN_ROLE; the reply is printed as is.
func runGemini(args []string, stdout, stderr io.Writer) int {
	model := ""
	if len(args) >= 2 && args[0] == "-m" {
		model, args = args[1], args[2:]
	}
	prompt := strings.TrimSpace(strings.Join(args, " "))
	if prompt == "-" {
		raw, err := io.ReadAll(os.Stdin)
		if err != nil {
			fmt.Fprintf(stderr, "foreman gemini: %v\n", err)
			return 1
		}
		prompt = strings.TrimSpace(string(raw))
	}
	if prompt == "" {
		fmt.Fprintln(stderr, geminiUsage)
		return 2
	}
	win := os.Getenv("FOREMAN_ROLE")
	if win == "" {
		fmt.Fprintln(stderr, "foreman gemini: 只能在需求窗口里用（环境变量 FOREMAN_ROLE 为空）")
		return 1
	}
	return runSocket("gemini", func(ctx context.Context, socket string) (string, error) {
		return client.WindowCap(ctx, socket, win, "gemini", model, prompt)
	}, stdout, stderr)
}
