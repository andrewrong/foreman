package main

import (
	"fmt"
	"github.com/andrewrong/foreman/internal/cli/keepercmd"
	"io"
	"os"

	"github.com/andrewrong/foreman/internal/keeper/configedit"
	"github.com/andrewrong/foreman/internal/keeper/deploy"
	"github.com/andrewrong/foreman/internal/keeper/services"
)

const configProposeServiceUsage = "usage: foreman config propose-service <name> --file <toml fragment> --reason <text> [--by <name>]"

// runConfigProposeService is `foreman config propose-service` (D-467): an AI
// window proposes a whole new [services.<name>] table. The fragment is applied
// to the live services file and judged with the keeper's own loader before
// anything is queued, so a refused proposal fails here with the reason; an
// accepted one is queued and still needs the owner's tap.
func runConfigProposeService(args []string, stdout, stderr io.Writer) int {
	var pos []string
	var file string
	e := services.Edit{Proposer: "ai"}
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--reason", "--by", "--file":
			if i+1 >= len(args) {
				fmt.Fprintln(stderr, configProposeServiceUsage)
				return 2
			}
			switch args[i] {
			case "--reason":
				e.Reason = args[i+1]
			case "--by":
				e.Proposer = args[i+1]
			default:
				file = args[i+1]
			}
			i++
		default:
			pos = append(pos, args[i])
		}
	}
	if len(pos) != 1 || file == "" {
		fmt.Fprintln(stderr, configProposeServiceUsage)
		return 2
	}
	e.Service = pos[0]
	home := os.Getenv("FOREMAN_HOME")
	if home == "" {
		fmt.Fprintln(stderr, "foreman config propose-service: FOREMAN_HOME is not set")
		return 1
	}
	raw, err := os.ReadFile(file)
	if err != nil {
		fmt.Fprintln(stderr, "foreman config propose-service:", err)
		return 1
	}
	e.Block = string(raw)
	id, err := queueNewService(home, e)
	if err != nil {
		fmt.Fprintln(stderr, "foreman config propose-service:", err)
		return 1
	}
	fmt.Fprintf(stdout, "proposal %s queued; the owner decides on the phone. foreman config proposal %s shows the outcome\n", id, id)
	return 0
}

// queueNewService judges e as the keeper will (its own loader with the
// projects as the last word) and queues it.
func queueNewService(home string, e services.Edit) (string, error) {
	id, err := configedit.Propose(home, e, func(after []byte) error {
		_, _, err := keepercmd.LoadWithServices(home, nil, after)
		return err
	})
	if err != nil {
		return "", err
	}
	return id, deploy.Enqueue(home, deploy.Request{ID: id, Edit: &e})
}
