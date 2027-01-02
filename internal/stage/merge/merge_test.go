package merge

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/forge/client"
	"github.com/andrewrong/foreman/internal/forge/ops"
	"github.com/andrewrong/foreman/internal/resource/gate"
	"github.com/andrewrong/foreman/internal/resource/ledger"
	"github.com/andrewrong/foreman/internal/resource/meter"
	"github.com/andrewrong/foreman/internal/spec/model"
	"github.com/andrewrong/privguard"
)

type fake struct {
	mu        sync.Mutex
	merged    bool
	mergeSHA  string // merge_commit_sha the forge reports for a merged PR
	mergeCode int    // 0 = success
	mergeBody string
	body      map[string]string
}

func (f *fake) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	switch r.Method + " " + r.URL.Path {
	case "GET /rate_limit":
		_ = json.NewEncoder(w).Encode(map[string]any{"resources": map[string]any{"core": map[string]any{"limit": 5000, "remaining": 5000, "reset": 1_800_003_600}}})
	case "GET /repos/acme/widgets/pulls/7":
		_ = json.NewEncoder(w).Encode(ops.PR{Number: 7, State: "open", Merged: f.merged, MergeSHA: f.mergeSHA})
	case "PUT /repos/acme/widgets/pulls/7/merge":
		_ = json.NewDecoder(r.Body).Decode(&f.body)
		if f.mergeCode != 0 {
			w.WriteHeader(f.mergeCode)
			body := f.mergeBody
			if body == "" {
				body = `{"message":"Head branch was modified. Review and try the merge again."}`
			}
			_, _ = w.Write([]byte(body))
			return
		}
		f.merged = true
		_ = json.NewEncoder(w).Encode(ops.MergeResult{SHA: "m3rge", Merged: true})
	default:
		http.NotFound(w, r)
	}
}

func newEnv(t *testing.T, f *fake) Env {
	t.Helper()
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	clk := clock.NewFake(time.Unix(1_800_000_000, 0))
	m := meter.NewStore()
	g := gate.New(gate.Options{Clock: clk, Config: meter.DefaultConfig(), Meters: m, Ledger: ledger.New()})
	o := ops.New(ops.Config{Client: client.New(client.Config{BaseURL: srv.URL, Token: "tok", Meters: m, Clock: clk}), Gate: g, Meters: m, Clock: clk})
	if err := o.EnsureFresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	return Env{Gate: func(context.Context, string, string) error { return nil }, Ops: o, Repo: ops.Repo{Owner: "acme", Name: "widgets"}, Check: privguard.TermsChecker{Path: filepath.Join(t.TempDir(), "sensitive-terms.txt")}}
}

func TestMergeStagePinsHeadAndIsIdempotent(t *testing.T) {
	f := &fake{}
	env := newEnv(t, f)
	call := ops.Call{Priority: gate.P2}
	ev, err := Merge(context.Background(), env, call, 7, "abc123")
	if err != nil || ev == nil || ev.Name != model.EventMerged || ev.Head != "m3rge" {
		t.Fatalf("event %+v err %v", ev, err)
	}
	if f.body["sha"] != "abc123" {
		t.Errorf("merge was not pinned to the head sha: %v", f.body)
	}
	// Already merged on GitHub (crash after the merge): merged again, no 2nd PUT.
	f.body = nil
	ev, err = Merge(context.Background(), env, call, 7, "abc123")
	if err != nil || ev == nil || ev.Name != model.EventMerged || f.body != nil {
		t.Fatalf("repeat: %+v err %v body %v", ev, err, f.body)
	}
}

func TestMergeStageConflictBecomesEvent(t *testing.T) {
	f := &fake{mergeCode: http.StatusUnprocessableEntity, mergeBody: `{"message":"merge conflict between base and head"}`}
	ev, err := Merge(context.Background(), newEnv(t, f), ops.Call{Priority: gate.P2}, 7, "abc123")
	if err != nil || ev == nil || ev.Name != model.EventMergeConflict {
		t.Fatalf("%+v err %v", ev, err)
	}
}

// test:merge-stage-github-answers (D-196): each answer the merge call can get
// has one outcome. A moved head or base is looked at again (no event, no fix
// step); a 405 that waiting cannot clear, a missing PR and a refused credential
// go to the owner in Chinese; a transient failure is returned as an error.
func TestMergeStageGithubAnswers(t *testing.T) {
	const (
		wait   = "wait"
		owner  = "owner"
		failed = "error"
	)
	for _, c := range []struct {
		name string
		code int
		body string
		want string
	}{
		{"head modified", 409, `{"message":"Head branch was modified. Review and try the merge again."}`, wait},
		{"head sha mismatch", 422, `{"message":"expected head sha didn't match current head ref."}`, wait},
		{"base modified", 405, `{"message":"Base branch was modified. Review and try the merge again."}`, wait},
		{"not mergeable", 405, `{"message":"Pull Request is not mergeable"}`, wait},
		{"checks pending", 405, `{"message":"Required status check \"ci\" is expected."}`, wait},
		{"review required", 405, `{"message":"At least 1 approving review is required by reviewers with write access."}`, owner},
		{"merge queue", 405, `{"message":"Repository rule violations found: merge queue required"}`, owner},
		{"bad credentials", 401, `{"message":"Bad credentials"}`, owner},
		{"permission", 403, `{"message":"Resource not accessible by personal access token"}`, owner},
		{"missing", 404, `{"message":"Not Found"}`, owner},
		{"server error", 502, `{"message":"Bad Gateway"}`, failed},
		{"validation", 422, `{"message":"Validation Failed"}`, failed},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := &fake{mergeCode: c.code, mergeBody: c.body}
			ev, err := Merge(context.Background(), newEnv(t, f), ops.Call{Priority: gate.P2}, 7, "abc123")
			var act *model.ActionError
			switch c.want {
			case wait:
				if err != nil || ev != nil {
					t.Fatalf("want a retry, got %+v err %v", ev, err)
				}
			case owner:
				if !errors.As(err, &act) || !containsHan(act.Reason) {
					t.Fatalf("want an owner-facing Chinese reason, got %+v err %v", ev, err)
				}
			default:
				if err == nil || errors.As(err, &act) {
					t.Fatalf("want a plain error, got %+v err %v", ev, err)
				}
			}
		})
	}
}

// A moved head is a pending wait: bounded by merge_waits through ci_progress at the deadline.
func TestMergeStageMovedHeadCountsAsWait(t *testing.T) {
	err := &client.HeadModified{}
	ev, e := waitOrError(*err, Request{PR: 7, DeadlinePassed: true})
	if e != nil || ev == nil || ev.Name != model.EventCIProgress {
		t.Fatalf("%+v %v", ev, e)
	}
	if ev, e = waitOrError(*err, Request{PR: 7}); e != nil || ev != nil {
		t.Fatalf("before the deadline: %+v %v", ev, e)
	}
}

func containsHan(s string) bool {
	for _, r := range s {
		if r >= 0x4e00 && r <= 0x9fff {
			return true
		}
	}
	return false
}

// TestLiveAlreadyMergedGetsMergeSha: a PR that is already merged (by a person,
// or foreman crashed after its own merge) reports the merge commit the forge
// names, not the PR head, so the requirement can later be marked live by a
// deploy that contains it (D-331).
func TestLiveAlreadyMergedGetsMergeSha(t *testing.T) {
	f := &fake{merged: true, mergeSHA: "sq4ash"}
	env := newEnv(t, f)
	call := ops.Call{Priority: gate.P2}
	ev, err := Merge(context.Background(), env, call, 7, "abc123")
	if err != nil || ev == nil || ev.Name != model.EventMerged || ev.Head != "sq4ash" {
		t.Fatalf("Merge: %+v err %v, want merged at the merge commit", ev, err)
	}
	res, err := Run(context.Background(), env, Request{ReqID: "R-demo-1", PR: 7, Head: "abc123", Priority: gate.P2})
	if err != nil || res.Event == nil || res.Event.Name != model.EventMerged || res.Event.Head != "sq4ash" {
		t.Fatalf("Run: %+v err %v, want merged at the merge commit", res.Event, err)
	}
	f.mergeSHA = ""
	if ev, _ := Merge(context.Background(), env, call, 7, "abc123"); ev == nil || ev.Head != "abc123" {
		t.Fatalf("without a merge commit the known head stays: %+v", ev)
	}
}

type failingChecker struct{ err error }

func (c failingChecker) Check(string) (privguard.Checked, int, error) {
	return privguard.Checked{}, 0, c.err
}

// Only a finding in the merge message hands off; a scanner that cannot run is
// retried. Neither merges (D-708).
func TestMergeStageTextFindingOrTrouble(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		err   error
		holds bool
	}{"finding": {&privguard.Refusal{}, true}, "trouble": {errors.New("scanner cannot run"), false}} {
		f := &fake{}
		env := newEnv(t, f)
		env.Check = failingChecker{c.err}
		ev, err := Merge(context.Background(), env, ops.Call{Priority: gate.P2}, 7, "abc123")
		if _, ok := model.ActionReason(err); err == nil || ok != c.holds || ev != nil || f.body != nil {
			t.Errorf("%s: event %+v err %v sent %v", name, ev, err, f.body)
		}
	}
}
