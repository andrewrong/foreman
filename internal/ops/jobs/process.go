package jobs

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/config/schema"
)

const (
	logCap    = 64 << 10 // of a job's output, only the end is kept
	noteCap   = 1200     // and of that, this much goes into a note
	noteLines = 10
	lineCap   = 200
)

// OwnGroup runs cmd in a process group of its own and, when its context ends,
// kills the whole group.
func OwnGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = 10 * time.Second
}

// tail keeps the last logCap bytes written to it.
type tail struct{ b []byte }

func (t *tail) Write(p []byte) (int, error) {
	t.b = append(t.b, p...)
	if len(t.b) > 2*logCap {
		t.b = append(t.b[:0], t.b[len(t.b)-logCap:]...)
	}
	return len(p), nil
}

func (t *tail) bytes() []byte { return t.b[max(0, len(t.b)-logCap):] }

// lastLines is the end of the output, short enough for a note.
func lastLines(out []byte) string {
	lines := strings.Split(strings.TrimRight(string(out), "\n"), "\n")
	lines = lines[max(0, len(lines)-noteLines):]
	for i, l := range lines {
		if len(l) > lineCap {
			lines[i] = l[:lineCap] + "…"
		}
	}
	s := strings.Join(lines, "\n")
	return strings.ToValidUTF8(s[max(0, len(s)-noteCap):], "")
}

// environment is what a job sees: enough to find the owner's files and tools,
// none of the daemon's other variables, then the job's own.
func environment(extra map[string]string) []string {
	var env []string
	for _, k := range []string{"HOME", "USER", "LOGNAME", "SHELL", "PATH", "TMPDIR", "LANG", "LC_ALL", "LC_CTYPE"} {
		if v, ok := os.LookupEnv(k); ok {
			env = append(env, k+"="+v)
		}
	}
	for k, v := range extra {
		env = append(env, k+"="+v)
	}
	return env
}

type outcome struct {
	result  string
	code    int
	problem string // why it could not start
	output  []byte
}

// execute runs the job until it ends or run is over. daemon is the context that
// ends with the daemon.
//
// The output pipe is ours, not exec's: a child that a group kill missed, because
// the script was just forking it, holds the pipe open. Waiting for the script
// and then killing the group again ends such a child at once.
func execute(daemon, run context.Context, j schema.Job) outcome {
	cmd := exec.CommandContext(run, j.Program, j.Args...)
	OwnGroup(cmd)
	cmd.Env, cmd.Dir = environment(j.Env), os.Getenv("HOME")
	read, write, err := os.Pipe()
	if err != nil {
		return outcome{result: resultUnstarted, problem: err.Error()}
	}
	defer func() { _ = read.Close() }()
	cmd.Stdout, cmd.Stderr = write, write
	err = cmd.Start()
	_ = write.Close()
	if err != nil {
		if daemon.Err() != nil {
			return outcome{result: resultInterrupted}
		}
		return outcome{result: resultUnstarted, problem: err.Error()}
	}
	var out tail
	copied := make(chan struct{})
	go func() {
		defer close(copied)
		_, _ = io.Copy(&out, read)
	}()
	err = cmd.Wait()
	// Nothing the job started outlives it.
	_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	select {
	case <-copied:
	case <-clock.Real().After(cmd.WaitDelay): // a process that left the group
		_ = read.Close()
		<-copied
	}
	o := outcome{result: resultOK, output: out.bytes(), code: cmd.ProcessState.ExitCode()}
	switch {
	case err == nil:
	case daemon.Err() != nil:
		o.result = resultInterrupted
	case errors.Is(context.Cause(run), context.DeadlineExceeded):
		o.result = resultTimeout
	default:
		o.result = resultFailed
	}
	return o
}
