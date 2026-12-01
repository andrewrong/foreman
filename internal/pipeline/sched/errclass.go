package sched

import (
	"context"
	"errors"
	"net"
	"strings"

	"github.com/andrewrong/foreman/internal/pipeline/state"
)

// statusError is a handler error that carries an HTTP status (the forge errors do).
type statusError interface{ HTTPStatus() int }

// transientMarkers are texts of errors that come from the network, the clock or lock contention and
// clear by themselves: git and subprocess errors reach the scheduler as plain strings.
func transientMarkers() []string {
	return []string{
		"connection reset", "connection refused", "broken pipe", "no such host", "i/o timeout", "timed out",
		"timeout", "unexpected eof", "tls handshake", "temporarily unavailable", "try again", "unable to lock",
		"cannot lock ref", "index.lock", "service unavailable", "bad gateway", "rate limit", "network is unreachable",
	}
}

// deterministic reports whether a handler error will fail the same way each time it is retried
// (D-193): a 4xx the request caused (not 401/403, 408, 429), or any other error that is not a
// network, timeout or lock-contention failure. 5xx, transport errors, timeouts and rate limits are
// transient and keep the infra backoff; they are never counted by the det_errors cap.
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
	var ne net.Error
	if errors.As(err, &ne) || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return false
	}
	msg := strings.ToLower(err.Error())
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
