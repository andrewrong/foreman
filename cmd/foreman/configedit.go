package main

import (
	"fmt"
	"github.com/andrewrong/foreman/internal/cli/keepercmd"
	"io"
	"os"
	"path/filepath"

	"github.com/andrewrong/foreman/internal/keeper/configedit"
	"github.com/andrewrong/foreman/internal/keeper/deploy"
	"github.com/andrewrong/foreman/internal/keeper/services"
)

const configProposeUsage = "usage: foreman config propose <service> <key> <value> --reason <text> [--by <name>]"

// runConfigPropose is `foreman config propose` (D-377): an AI window or
// session proposes one non-secret change of a service declaration. The same
// validation the keeper applies runs first, so a refused proposal fails here
// with the reason; an accepted one is queued and still needs the owner's tap.
func runConfigPropose(args []string, stdout, stderr io.Writer) int {
	e := services.Edit{Proposer: "ai"}
	pos, ok := parseReasonBy(args, &e)
	if !ok {
		fmt.Fprintln(stderr, configProposeUsage)
		return 2
	}
	if len(pos) != 3 {
		fmt.Fprintln(stderr, configProposeUsage)
		return 2
	}
	e.Service, e.Key, e.Value = pos[0], pos[1], pos[2]
	home := os.Getenv("FOREMAN_HOME")
	if home == "" {
		fmt.Fprintln(stderr, "foreman config propose: FOREMAN_HOME is not set")
		return 1
	}
	if err := e.Validate(); err != nil {
		fmt.Fprintln(stderr, "foreman config propose:", err)
		return 1
	}
	all, err := keepercmd.Services(home)
	if err != nil {
		fmt.Fprintln(stderr, "foreman config propose:", err)
		return 1
	}
	if all[e.Service] == nil {
		fmt.Fprintf(stderr, "foreman config propose: no service %q declared\n", e.Service)
		return 1
	}
	id, err := configedit.NewID()
	if err == nil {
		err = deploy.Enqueue(home, deploy.Request{ID: id, Edit: &e})
	}
	if err != nil {
		fmt.Fprintln(stderr, "foreman config propose:", err)
		return 1
	}
	fmt.Fprintf(stdout, "proposal %s queued; the owner decides on the phone. foreman config proposal %s shows the outcome\n", id, id)
	return 0
}

// runConfigProposal is `foreman config proposal <id>`: where a proposal stands.
func runConfigProposal(args []string, stdout, stderr io.Writer) int {
	home := os.Getenv("FOREMAN_HOME")
	if len(args) != 1 || home == "" || filepath.Base(args[0]) != args[0] {
		fmt.Fprintln(stderr, "usage: foreman config proposal <id> (FOREMAN_HOME must be set)")
		return 2
	}
	phase, outcome, ok := configedit.Outcome(home, args[0])
	if !ok {
		fmt.Fprintln(stdout, "pending: the keeper has not picked the proposal up yet")
		return 0
	}
	fmt.Fprintf(stdout, "%s %s\n", phase, outcome)
	return 0
}

// parseReasonBy reads --reason and --by into e and returns the positional
// arguments; ok is false when a flag has no value.
func parseReasonBy(args []string, e *services.Edit) (pos []string, ok bool) {
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--reason", "--by":
			if i+1 >= len(args) {
				return nil, false
			}
			if args[i] == "--reason" {
				e.Reason = args[i+1]
			} else {
				e.Proposer = args[i+1]
			}
			i++
		default:
			pos = append(pos, args[i])
		}
	}
	return pos, true
}
