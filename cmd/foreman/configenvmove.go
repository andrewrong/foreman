package main

import (
	"fmt"
	"io"
	"os"

	"github.com/andrewrong/foreman/internal/keeper/configedit"
	"github.com/andrewrong/foreman/internal/keeper/deploy"
	"github.com/andrewrong/foreman/internal/keeper/services"
)

const configEnvMoveUsage = "usage: foreman config env-split|env-join <service> --reason <text> [--by <name>]"

// runConfigEnvMove is `foreman config env-split|env-join` (D-461): it plans the
// verbatim move of one service's env between services.toml and its env file
// against the services file of FOREMAN_HOME and queues it; the owner decides on
// the phone.
func runConfigEnvMove(move string, args []string, stdout, stderr io.Writer) int {
	var pos []string
	e := services.Edit{Proposer: "ai", Move: move}
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--reason", "--by":
			if i+1 >= len(args) {
				fmt.Fprintln(stderr, configEnvMoveUsage)
				return 2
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
	if len(pos) != 1 {
		fmt.Fprintln(stderr, configEnvMoveUsage)
		return 2
	}
	e.Service = pos[0]
	home := os.Getenv("FOREMAN_HOME")
	if home == "" {
		fmt.Fprintln(stderr, "foreman config env-"+move+": FOREMAN_HOME is not set")
		return 1
	}
	id, err := configedit.ProposeMove(home, e)
	if err == nil {
		err = deploy.Enqueue(home, deploy.Request{ID: id, Edit: &e})
	}
	if err != nil {
		fmt.Fprintln(stderr, "foreman config env-"+move+":", err)
		return 1
	}
	fmt.Fprintf(stdout, "proposal %s queued; the owner decides on the phone. foreman config proposal %s shows the outcome\n", id, id)
	return 0
}
