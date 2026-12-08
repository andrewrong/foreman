package dockerway

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"strings"
)

// Cmd is one docker invocation: the arguments after "docker", the directory it
// runs in and the variables added to the keeper's own environment.
type Cmd struct {
	Dir  string
	Env  []string // KEY=VALUE
	Args []string
}

// Runner runs docker. Tests replace it; production uses ExecRunner.
type Runner interface {
	// Run returns the combined output of the command.
	Run(ctx context.Context, c Cmd) (string, error)
}

// ExecRunner runs the docker CLI through os/exec.
type ExecRunner struct{}

// Run implements Runner.
func (ExecRunner) Run(ctx context.Context, c Cmd) (string, error) {
	cmd := exec.CommandContext(ctx, "docker", c.Args...)
	cmd.Dir = c.Dir
	cmd.Env = append(os.Environ(), c.Env...)
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	err := cmd.Run()
	return out.String(), err
}

func tail(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) > n {
		return "..." + s[len(s)-n:]
	}
	return s
}
