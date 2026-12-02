package sched

import (
	"context"
	"errors"
	"io"
	"net"
	"os/exec"
	"strings"
	"syscall"

	"github.com/andrewrong/foreman/internal/pipeline/state"
)

// statusError is a handler error that carries an HTTP status (the forge errors do).
type statusError interface{ HTTPStatus() int }

// transientMarkers are texts of errors that come from the network, the clock, lock contention,
// resource exhaustion or an overloaded service and clear by themselves: git, sqlite, subprocess
// and harness errors reach the scheduler as plain strings, so what the chain does not keep as a
// type is matched here (lower case).
func transientMarkers() []string {
	return []string{
		"connection reset", "connection refused", "broken pipe", "no such host", "could not resolve host",
		"i/o timeout", "timed out", "timeout", "unexpected eof", "early eof", "the remote end hung up",
		"tls handshake", "temporarily unavailable", "try again", "unable to lock", "cannot lock ref",
		"index.lock", "service unavailable", "bad gateway", "rate limit", "network is unreachable",
		"could not read from remote repository", "failed to connect", "context deadline exceeded",
		"database is locked", "sqlite_busy", "sqlite_locked", "signal: killed", "no space left on device",
		"resource exhausted", "cannot allocate memory", "too many open files", "overloaded",
		"launcher did not record pid.json", "returned error: 5", "returned error: 429", "returned error: 408",
	}
}

// authMarkers are texts that look like a transport failure but will repeat: a rejected credential
// or a missing repository (a 403 that is a rate limit stays transient).
func authMarkers() []string {
	return []string{"permission denied (publickey)", "authentication failed", "repository not found",
		"returned error: 401", "returned error: 403", "returned error: 404", "invalid username or password"}
}

// transientErrno are the syscall errors that clear by themselves or on a later attempt.
func transientErrno(e syscall.Errno) bool {
	switch e {
	case syscall.ENOMEM, syscall.EMFILE, syscall.ENFILE, syscall.ENOSPC, syscall.EAGAIN, syscall.EBUSY,
		syscall.ECONNRESET, syscall.ECONNREFUSED, syscall.ECONNABORTED, syscall.EPIPE, syscall.ETIMEDOUT,
		syscall.EHOSTUNREACH, syscall.ENETUNREACH, syscall.ENETDOWN, syscall.EINTR:
		return true
	}
	return false
}

// transientTyped reports a transient failure the error chain keeps as a type.
func transientTyped(err error) bool {
	var ne net.Error
	var en syscall.Errno
	var xe *exec.ExitError
	var ee *exec.Error
	switch {
	case errors.As(err, &en): // before net.Error: syscall.Errno implements it, and EPERM must not count as transient
		return transientErrno(en)
	case errors.As(err, &ne), errors.Is(err, context.DeadlineExceeded), errors.Is(err, context.Canceled),
		errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF):
		return true
	case errors.As(err, &xe):
		ws, ok := xe.Sys().(syscall.WaitStatus)
		return ok && ws.Signaled() // killed by a signal (the OOM killer): not the command's verdict
	case errors.As(err, &ee):
		return !errors.Is(ee.Err, exec.ErrNotFound) // could not start (fork, fd, memory); a missing binary stays
	}
	return false
}

// deterministic reports whether a handler error will fail the same way each time it is retried
// (D-193): a 4xx the request caused (not 401/403, 408, 429), or any other error that is not a
// network, timeout, resource or overload failure. Transient ones keep the infra backoff and are
// never counted by the det_errors cap.
func deterministic(err error) bool {
	if err == nil {
		return false
	}
	var se statusError
	if errors.As(err, &se) {
		switch st := se.HTTPStatus(); {
		case st >= 500, st == 401, st == 403, st == 408, st == 429:
			return false
		case st >= 400:
			return true
		}
		return false // a forge error without a status is a transport failure
	}
	if transientTyped(err) {
		return false
	}
	msg := strings.ToLower(err.Error())
	if strings.HasSuffix(msg, ": eof") || msg == "eof" {
		return false
	}
	if !strings.Contains(msg, "rate limit") {
		for _, m := range authMarkers() {
			if strings.Contains(msg, m) {
				return true
			}
		}
	}
	for _, m := range transientMarkers() {
		if strings.Contains(msg, m) {
			return false
		}
	}
	return true
}

// errorSignature is the repeat key of a handler error: the normalised message (ids, SHAs, numbers
// stripped), with the deterministic prefix when the error is one (D-193).
func errorSignature(detail string, det bool) string {
	sig := state.FailureSignature([]string{"tick"}, detail)
	if det {
		return state.DeterministicPrefix + sig
	}
	return sig
}
