package integrate

import (
	"errors"
	"testing"

	"github.com/andrewrong/foreman/internal/forge/client"
	"github.com/andrewrong/foreman/internal/forge/ops"
	"github.com/andrewrong/foreman/internal/spec/model"
)

func han(s string) bool {
	for _, r := range s {
		if r >= 0x4e00 && r <= 0x9fff {
			return true
		}
	}
	return false
}

// test:integrate-github-answers (D-196): each refusal of the PR calls has one outcome. A wait
// (rate limits, the gate) clears at the next tick or is lease_wait at the deadline; a PR that
// already exists is found by the next poll; a refused credential, a missing repository and a
// branch without commits go to the owner in Chinese; anything else is returned.
func TestIntegrateGithubAnswers(t *testing.T) {
	t.Parallel()
	const (
		wait  = "wait"
		owner = "owner"
		fail  = "error"
		fine  = "nil"
	)
	base := func(status int, msg string) client.Base { return client.Base{Status: status, Message: msg} }
	for _, c := range []struct {
		name string
		err  error
		want string
	}{
		{"primary limit", client.RateLimited{}, wait},
		{"secondary limit", client.SecondaryLimited{Base: base(403, "secondary rate limit")}, wait},
		{"gate", ops.Waiting{}, wait},
		{"bad credentials", client.Unauthorized{Base: base(401, "Bad credentials")}, owner},
		{"not found", client.NotFound{Base: base(404, "Not Found")}, owner},
		{"already exists", client.Unprocessable{Base: base(422, "Validation Failed: A pull request already exists for acme:foreman/R-1.")}, fine},
		{"no commits", client.Unprocessable{Base: base(422, "Validation Failed: No commits between main and foreman/R-1")}, owner},
		{"other validation", client.Unprocessable{Base: base(422, "Validation Failed")}, fail},
		{"server error", client.APIError{Base: base(502, "Bad Gateway")}, fail},
	} {
		for _, deadline := range []bool{false, true} {
			t.Run(c.name, func(t *testing.T) {
				var res Result
				err := createRefused(c.err, Request{DeadlinePassed: deadline}, &res)
				checkOutcome(t, c.want, deadline, err, res)
			})
		}
	}
}

// test:integrate-push-refusal-needs-owner (D-196): a push refused by branch protection, a repository
// rule, a hook or a credential is told to the owner; a network failure is retried as an error.
func TestIntegratePushRefusalNeedsOwner(t *testing.T) {
	t.Parallel()
	for text, want := range map[string]bool{
		"remote: error: GH006: Protected branch update failed for refs/heads/foreman/R-1":        true,
		"remote: error: GH013: Repository rule violations found for refs/heads/foreman/R-1":      true,
		"! [remote rejected] foreman/R-1 -> foreman/R-1 (pre-receive hook declined)":             true,
		"fatal: Authentication failed for 'https://github.com/acme/widgets.git/'":                true,
		"ERROR: Permission to acme/widgets.git denied to deploy-key.":                            true,
		"fatal: unable to access 'https://github.com/acme/widgets.git/': Could not resolve host": false,
		"error: RPC failed; HTTP 502 curl 22":                                                    false,
	} {
		if got := pushNeedsHuman(errors.New(text)); got != want {
			t.Errorf("%q: got %v, want %v", text, got, want)
		}
	}
}

func checkOutcome(t *testing.T, want string, deadline bool, err error, res Result) {
	t.Helper()
	var act *model.ActionError
	switch want {
	case "wait":
		if err != nil {
			t.Fatalf("want nil, got %v", err)
		}
		if (res.Event != nil) != deadline || res.Event != nil && res.Event.Name != model.EventLeaseWait {
			t.Errorf("deadline %v event %+v", deadline, res.Event)
		}
	case "nil":
		if err != nil || res.Event != nil {
			t.Errorf("err %v event %+v", err, res.Event)
		}
	case "owner":
		if !errors.As(err, &act) || !han(act.Reason) {
			t.Errorf("want a Chinese owner reason, got %v", err)
		}
	default:
		if err == nil || errors.As(err, &act) {
			t.Errorf("want a plain error, got %v", err)
		}
	}
}
