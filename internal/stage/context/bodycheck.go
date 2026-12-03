package context

import (
	"bytes"
	"io"
	"sync"
)

// BodyCheckResult is what a project's pr.body_check command (D-165) said.
// Passed is exit code 0. Output is the combined stdout and stderr, redacted
// (C-09) and cut to its last lines. It lives here because both stage/check
// (which runs the command) and stage/integrate (which holds the PR on a
// failure) need it and siblings may not import each other (MD-11).
type BodyCheckResult struct {
	Passed bool
	Code   int
	Output string
	// Stdout is the standard output alone, redacted and cut to its first
	// 8 KB; pr.body_derive (D-258) reads its lines, where stderr must not
	// become body text.
	Stdout string
}

// BodyStreams collects the two output streams of a body command: Combined holds
// both in arrival order, StdoutOnly the first. The launcher (or exec) copies the
// streams from separate goroutines, so every write is under one lock. It lives
// here for the same reason as BodyCheckResult: the production runner and the
// integrate tests share one writer.
type BodyStreams struct {
	mu                     sync.Mutex
	combined, stdoutBuffer bytes.Buffer
}

// StdoutWriter and StderrWriter are the writers to hand to the command.
func (s *BodyStreams) StdoutWriter() io.Writer { return streamWriter{s, true} }
func (s *BodyStreams) StderrWriter() io.Writer { return streamWriter{s, false} }

// Combined is stdout and stderr in arrival order; StdoutOnly is stdout alone.
// Read them after the command has ended.
func (s *BodyStreams) Combined() string { s.mu.Lock(); defer s.mu.Unlock(); return s.combined.String() }
func (s *BodyStreams) StdoutOnly() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.stdoutBuffer.String()
}

type streamWriter struct {
	s      *BodyStreams
	stdout bool
}

func (w streamWriter) Write(p []byte) (int, error) {
	w.s.mu.Lock()
	defer w.s.mu.Unlock()
	if w.stdout {
		w.s.stdoutBuffer.Write(p)
	}
	return w.s.combined.Write(p)
}
