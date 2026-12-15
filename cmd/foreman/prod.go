package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	"github.com/andrewrong/foreman/internal/api/client"
	"github.com/andrewrong/foreman/internal/api/server"
	"github.com/andrewrong/foreman/internal/app/stages"
)

const prodUsage = `usage: foreman prod [--as <name>] <project> list | log <service> [--since 2h] [--grep RE] [--tail N] | sql <db> "<statement>" | http <service> [<path>] | audit [--since 24h]`

// errSessionSockGone is what a session sees when its prod socket does not
// answer: the daemon not running is the wrong thing to say here (D-339).
var errSessionSockGone = errors.New("this session's prod socket (" + stages.ProdSockEnv + ") does not answer: foremand may have restarted while the session kept running, " +
	"or the project's access.local_bind is off so the sandbox hides it; foreman prod works again in the next run, or after the owner turns local_bind on")

// runProd is `foreman prod` (D-335): it forwards one call to foremand, which
// holds the credentials, masks the answer and audits the call. There is no
// direct fallback.
func runProd(args []string, stdout, stderr io.Writer) int {
	req, ok := parseProd(args)
	if !ok {
		fmt.Fprintln(stderr, prodUsage)
		return 2
	}
	if why := os.Getenv(stages.ProdUnavailableEnv); why != "" {
		// The daemon told this session why it has no usable prod socket (D-339).
		fmt.Fprintf(stderr, "foreman prod is unavailable in this session: %s\n", why)
		return 1
	}
	do := func(ctx context.Context, socket string) (string, error) { return client.Prod(ctx, socket, req) }
	if sock := os.Getenv(stages.ProdSockEnv); sock != "" {
		// A session talks to its own socket (D-337); the daemon names the caller.
		return runSocketAt("prod", sock, func(ctx context.Context, socket string) (string, error) {
			msg, err := do(ctx, socket)
			if errors.Is(err, client.ErrDaemonDown) {
				return "", errSessionSockGone
			}
			return msg, err
		}, stdout, stderr)
	}
	if req.As == "" {
		req.As = os.Getenv("FOREMAN_CALLER")
	}
	return runSocket("prod", do, stdout, stderr)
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
		if len(ops) < 1 || len(ops) > 2 || r.Since != "" || logFlags {
			return false
		}
		r.Target = ops[0]
		if len(ops) == 2 {
			r.Path = ops[1]
		}
	case "audit":
		return len(ops) == 0 && !logFlags
	default:
		return false
	}
	return true
}
