package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/andrewrong/foreman/internal/harness/api"
	stagecheck "github.com/andrewrong/foreman/internal/stage/check"
)

// maxStopBlocks is how many times the Stop hook may send a session back to fix
// result.json; after that the session may end and foremand judges the file
// (D-152): a model that cannot fix it must not loop forever.
const maxStopBlocks = 3

// runResult is "foreman result check": the self-check of result.json that
// sessions run themselves and that the Stop hook runs for them (D-152).
func runResult(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 || args[0] != "check" {
		fmt.Fprintln(stderr, "usage: foreman result check [--role r --run-id id --acceptance a,b --hook] <result.json>")
		return 2
	}
	fs := flag.NewFlagSet("result check", flag.ContinueOnError)
	fs.SetOutput(stderr)
	role := fs.String("role", "", "role of the run (default: read from the file)")
	runID := fs.String("run-id", "", "run id (default: read from the file)")
	scope := fs.String("scope", "step", "step or requirement")
	acc := fs.String("acceptance", "", "comma-separated acceptance ids a coder result must cover")
	hook := fs.Bool("hook", false, "run as a Claude Code Stop hook: exit 2 blocks the stop")
	if err := fs.Parse(args[1:]); err != nil || fs.NArg() != 1 {
		fmt.Fprintln(stderr, "usage: foreman result check [--role r --run-id id --acceptance a,b --hook] <result.json>")
		return 2
	}
	path := fs.Arg(0)
	ctx := api.ResultContext{RunID: *runID, Role: api.Role(*role), Scope: *scope}
	if *acc != "" {
		ctx.AcceptanceIDs = strings.Split(*acc, ",")
	}
	if *hook {
		_, _ = io.Copy(io.Discard, os.Stdin) // the hook payload is not needed
	}
	fillFromFile(path, &ctx)
	problems, warnings := api.CheckResultFile(path, ctx)
	if len(problems) == 0 {
		var w []string
		problems, w = l0Problems(path)
		warnings = append(warnings, w...)
	}
	for _, w := range warnings {
		fmt.Fprintln(stderr, "warning:", w)
	}
	if len(problems) == 0 {
		fmt.Fprintln(stdout, "result.json ok")
		return 0
	}
	msg := "result.json is invalid; fix it and finish again:\n- " + strings.Join(problems, "\n- ")
	if !*hook {
		fmt.Fprintln(stderr, msg)
		return 1
	}
	counter := path + ".stop-blocks"
	n := 0
	if b, err := os.ReadFile(counter); err == nil {
		n, _ = strconv.Atoi(strings.TrimSpace(string(b)))
	}
	if n >= maxStopBlocks {
		return 0 // let the session end; foremand judges the file
	}
	_ = os.WriteFile(counter, []byte(strconv.Itoa(n+1)), 0o600)
	fmt.Fprintln(stderr, msg)
	return 2
}

// fillFromFile takes role and run id from the file itself when the caller gave
// none, so "foreman result check <path>" works by hand; an unreadable or
// undecodable file leaves them empty and fails the check on its own.
func fillFromFile(path string, ctx *api.ResultContext) {
	if ctx.RunID != "" && ctx.Role != "" {
		return
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return
	}
	var own struct {
		RunID string   `json:"run_id"`
		Role  api.Role `json:"role"`
	}
	if json.Unmarshal(raw, &own) != nil {
		return
	}
	if ctx.RunID == "" {
		ctx.RunID = own.RunID
	}
	if ctx.Role == "" {
		ctx.Role = own.Role
	}
}

// l0Problems holds an accepted coder result to the session's L0 script (D-222):
// a result that reports ok must come with a passing run on the current code or
// an explicit l0_waiver.
func l0Problems(path string) (problems, warnings []string) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, nil
	}
	var res struct {
		Status   string `json:"status"`
		L0Waiver string `json:"l0_waiver"`
	}
	if json.Unmarshal(raw, &res) != nil || res.Status != "ok" {
		return nil, nil
	}
	p, w := stagecheck.L0Gate(context.Background(), filepath.Dir(path), res.L0Waiver)
	if p != "" {
		problems = []string{p}
	}
	if w != "" {
		warnings = []string{w}
	}
	return problems, warnings
}
