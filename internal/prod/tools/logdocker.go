package tools

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/config/schema"
)

const (
	// dockerTimeout bounds one docker logs call.
	dockerTimeout = 20 * time.Second
	// dockerGrepFetch is how many trailing lines are fetched when --grep is
	// set, so the filter has more than the last few lines to match.
	dockerGrepFetch = 5000
	// dockerErrMax bounds the docker output quoted in an error.
	dockerErrMax = 500
)

func runDocker(ctx context.Context, name string, args ...string) ([]byte, error) {
	return exec.CommandContext(ctx, name, args...).CombinedOutput()
}

// dockerLog reads the newest filtered lines of a container's log with
// "docker logs --tail N [--since T] <container>" (D-432): fixed argv, no shell,
// read-only, bounded by dockerTimeout.
func (b *Broker) dockerLog(ctx context.Context, container string, f *logFilter, grep, capped bool, bound int) ([]string, bool, error) {
	if !schema.ContainerNameRE.MatchString(container) {
		return nil, false, errors.New("the container name is not a plain docker name")
	}
	fetch := bound
	if capped {
		fetch++ // one more than the cap shows whether the log was cut
	}
	if grep && fetch < dockerGrepFetch {
		fetch = dockerGrepFetch
	}
	args := []string{"logs", "--tail", strconv.Itoa(fetch)}
	if !f.since.IsZero() {
		args = append(args, "--since", f.since.UTC().Format(time.RFC3339))
	}
	args = append(args, container)
	run := b.Exec
	if run == nil {
		run = runDocker
	}
	ctx, cancel := clock.WithTimeout(ctx, b.Clock, dockerTimeout)
	defer cancel()
	out, err := run(ctx, "docker", args...)
	if err != nil {
		if ctx.Err() != nil {
			return nil, false, errors.New("docker logs timed out")
		}
		msg := strings.TrimSpace(string(out))
		if len(msg) > dockerErrMax {
			msg = msg[:dockerErrMax]
		}
		return nil, false, fmt.Errorf("docker logs failed: %s", msg)
	}
	var kept []string
	if text := strings.TrimRight(string(out), "\n"); text != "" {
		// --since is docker's; the filter here only applies --grep.
		for _, l := range strings.Split(text, "\n") {
			if f.re == nil || f.re.MatchString(l) {
				kept = append(kept, l)
			}
		}
	}
	dropped := false
	if len(kept) > bound {
		dropped = true
		kept = kept[len(kept)-bound:]
	}
	return kept, dropped, nil
}
