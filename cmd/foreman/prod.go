package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	"github.com/andrewrong/foreman/internal/api/client"
	"github.com/andrewrong/foreman/internal/api/server"
)

const prodUsage = `usage: foreman prod [--as <name>] <project> list | log <service> [--since 2h] [--grep RE] [--tail N] | sql <db> "<statement>" | http <name> | audit [--since 24h]`

// runProd is `foreman prod` (D-335): it forwards one call to foremand, which
// holds the credentials, masks the answer and audits the call. There is no
// direct fallback.
func runProd(args []string, stdout, stderr io.Writer) int {
	req, ok := parseProd(args)
	if !ok {
		fmt.Fprintln(stderr, prodUsage)
		return 2
	}
	if sock := os.Getenv("FOREMAN_PROD_SOCK"); sock != "" {
		// A session talks to its own socket (D-337); the daemon names the caller.
		msg, err := client.Prod(context.Background(), sock, req)
		if err != nil {
			fmt.Fprintf(stderr, "foreman prod: %v\n", err)
			return 1
		}
		fmt.Fprintln(stdout, msg)
		return 0
	}
	if req.As == "" {
		req.As = os.Getenv("FOREMAN_CALLER")
	}
	return runSocket("prod", func(ctx context.Context, socket string) (string, error) {
		return client.Prod(ctx, socket, req)
	}, stdout, stderr)
}

// parseProd reads the arguments; flags of a tool may follow its operands.
func parseProd(args []string) (server.ProdRequest, bool) {
	var r server.ProdRequest
	if len(args) >= 2 && args[0] == "--as" {
		r.As, args = args[1], args[2:]
	}
	if len(args) < 2 || strings.HasPrefix(args[0], "-") {
		return r, false
	}
	r.Project, r.Tool, args = args[0], args[1], args[2:]
	var operands []string
	for i := 0; i < len(args); i++ {
		if !strings.HasPrefix(args[i], "--") {
			operands = append(operands, args[i])
			continue
		}
		if i+1 >= len(args) {
			return r, false
		}
		val := args[i+1]
		i++
		switch args[i-1] {
		case "--since":
			r.Since = val
		case "--grep":
			r.Grep = val
		case "--tail":
			n, err := strconv.Atoi(val)
			if err != nil || n <= 0 {
				return r, false
			}
			r.Tail = n
		default:
			return r, false
		}
	}
	return r, prodOperands(&r, operands)
}

// prodOperands checks the operands and flags each tool accepts.
func prodOperands(r *server.ProdRequest, ops []string) bool {
	logFlags := r.Grep != "" || r.Tail != 0
	switch r.Tool {
	case "list":
		return len(ops) == 0 && r.Since == "" && !logFlags
	case "log":
		if len(ops) != 1 {
			return false
		}
		r.Target = ops[0]
	case "sql":
		if len(ops) != 2 || r.Since != "" || logFlags {
			return false
		}
		r.Target, r.Stmt = ops[0], ops[1]
	case "http":
		if len(ops) != 1 || r.Since != "" || logFlags {
			return false
		}
		r.Target = ops[0]
	case "audit":
		return len(ops) == 0 && !logFlags
	default:
		return false
	}
	return true
}
