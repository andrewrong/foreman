package kit

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/andrewrong/foreman/internal/forge/ops"
)

// secretScanWorkflow is the one workflow the fake repository has (OB-7).
const secretScanWorkflow = "name: secrets\non:\n  pull_request:\n  push:\njobs:\n  scan:\n    runs-on: ubuntu-latest\n    steps:\n      - uses: gitleaks/gitleaks-action@v2\n"

// CreatedPR is a pull request as the fake received it (ops.NewPR holds
// privguard.Checked, which has no JSON form).
type CreatedPR struct {
	Title string `json:"title"`
	Head  string `json:"head"`
	Base  string `json:"base"`
	Body  string `json:"body"`
}

// CiOutcome is how one attempt of the L1 workflow ends.
type CiOutcome struct {
	// Conclusion is any value GitHub gives a completed run: success, failure, cancelled,
	// timed_out, startup_failure, neutral, skipped, action_required, stale, or one it adds later.
	Conclusion string
	Log        string // job log text served by OP-10
	// NoSteps: the job executed no step and has no log (GitHub never started it);
	// Annotation is the message of its check run annotation.
	NoSteps    bool
	Annotation string
	// Labels are the job's runs-on labels; nil is ubuntu-latest.
	Labels []string
}

// CiHead is the fake CI's memory of one head sha. phase: -1 the failed jobs
// were just rerun (the old check run is still listed, the workflow run is
// queued again), 0 not started reading, 1 finished.
type CiHead struct {
	Attempt, Phase int
	// Run is the id of the head's workflow run.
	Run int64
	// Fixed: a head whose runs are long finished (the default branch's): it reads
	// complete at once and no rerun touches it.
	Fixed bool
	// done is when the runs of attempt doneAttempt were first listed finished;
	// lag counts the listings that still show the previous attempt after a rerun.
	done        time.Time
	doneAttempt int
	lag         int
}

// FakeGitHub is an httptest GitHub for owner "acme", repo "widgets": it keeps
// one PR, runs L1 as a small state machine per head sha (in progress on the
// first read, then the outcome plan gives; a rerun starts a new attempt) and
// records every write.
type FakeGitHub struct {
	Mu sync.Mutex
	// headOf resolves a branch of the (local bare) remote to its sha.
	HeadOf func(branch string) string
	// baseConclusion is the conclusion of the latest push run on main.
	BaseConclusion string
	// BaseRuns, when set, are the push runs of the default branch instead of the one
	// run above. The listing then carries an ETag and answers If-None-Match with 304,
	// counted in Revalidated. BasePerPage is the page size of the last such listing.
	BaseRuns    []ops.Run
	Revalidated int
	BasePerPage string
	// BaseHang keeps every listing of the default branch's runs unanswered.
	BaseHang bool
	// plan gives the outcome of attempt n (0 = first run, 1 = after a rerun) of
	// L1 on a head; nil means success.
	Plan func(head string, attempt int) CiOutcome
	// pending keeps every L1 run in progress forever.
	Pending bool
	// Now, when set, gives workflow runs their updated_at (the time the fake
	// finished them); HideTimes lists them without it. RerunLag listings after a
	// rerun still show the finished previous attempt, as GitHub does briefly.
	Now       func() time.Time
	HideTimes bool
	RerunLag  int
	// NoChecks is a token without the Checks permission on a private repository
	// (or a public one when Public): check runs and annotations answer 403, and
	// the checks are read from the jobs.
	NoChecks, Public bool
	// RerunStatus, when set, is the HTTP status every rerun is refused with.
	RerunStatus int
	// NoRuns lists no check run and no workflow run for any head: the CI never started.
	NoRuns bool
	// limited answers the PR list with a primary rate limit (reset one hour
	// after resetUnix).
	Limited   bool
	ResetUnix int64
	// updateBranch merges the default branch into the PR branch of the remote
	// (what GitHub's update-branch does); nil answers 422.
	UpdateBranch func(branch string) error
	// MergeFail answers the merge of the pull request from head branch with (status, message)
	// when it returns a status above 0 (D-193: a permanent error only a person can fix).
	MergeFail func(branch string) (int, string)
	// Workflows are more files of .github/workflows besides the secret scan
	// (nil: none); WorkflowFail, when set, is the HTTP status the directory
	// listing answers (403 is a primary rate limit).
	Workflows    map[string]string
	WorkflowFail int
	// NoSecretScan leaves the secret scan out of the listing (OB-7, D-729).
	NoSecretScan bool
	// NoAccess answers every read of the repository 404, as GitHub does for a
	// private repository the token cannot read (D-633).
	NoAccess bool
	// SecondaryLimit answers the next n requests (rate_limit excepted) with
	// GitHub's secondary rate limit: 403, a Retry-After header and the
	// documentation url, and no x-ratelimit-remaining of 0 (D-196).
	SecondaryLimit int
	// Comments are the issue comments received (POST /issues/N/comments).
	Comments []string

	// MergedHead, when set, is the head sha a merged pull request keeps (a person merged a head
	// other than the one foreman has); otherwise a PR's head follows its branch.
	MergedHead string

	Pr      *ops.PR         // the first pull request (#7)
	Others  map[int]*ops.PR // pull requests of other branches (#8, ...)
	Heads   map[string]*CiHead
	Logs    map[int64]string
	Jobs    map[int64]CiOutcome // job id -> how its attempt ended
	Created []CreatedPR
	// DeletedBranches are the remote branches deleted (DELETE git/refs/heads/<branch>).
	DeletedBranches []string
	Merges          []map[string]string
	Requests        []string
	MergeResult     string
}

func (f *FakeGitHub) Outcome(head string, attempt int) CiOutcome {
	if f.Plan == nil {
		return CiOutcome{Conclusion: "success"}
	}
	return f.Plan(head, attempt)
}

func (f *FakeGitHub) Head(sha string) *CiHead {
	h := f.Heads[sha]
	if h == nil {
		h = &CiHead{Run: int64(41 + len(f.Heads))}
		f.Heads[sha] = h
	}
	return h
}

// CheckRuns is OP-07 for a head: each read advances the fake CI one phase.
func (f *FakeGitHub) CheckRuns(head string) []ops.CheckRun {
	if f.NoRuns {
		return []ops.CheckRun{}
	}
	h := f.Head(head)
	run := ops.CheckRun{ID: int64(100 + h.Attempt), Name: "ci", HeadSHA: head, Status: "in_progress"}
	if f.Pending {
		return []ops.CheckRun{run}
	}
	if h.Fixed {
		out := f.Outcome(head, 0)
		run.ID, run.Status, run.Conclusion = 900, "completed", out.Conclusion
		f.Jobs[run.ID] = out
		if !out.NoSteps {
			f.Logs[run.ID] = out.Log
		}
		return []ops.CheckRun{run}
	}
	switch h.Phase {
	case -1: // stale: the previous attempt's failure is still listed
		old := f.Outcome(head, h.Attempt-1)
		run.ID, run.Status, run.Conclusion = int64(100+h.Attempt-1), "completed", old.Conclusion
		h.Phase = 0
	case 0:
		h.Phase = 1
	default:
		out := f.Outcome(head, h.Attempt)
		run.Status, run.Conclusion = "completed", out.Conclusion
		f.Jobs[run.ID] = out
		if !out.NoSteps {
			f.Logs[run.ID] = out.Log
		}
	}
	return []ops.CheckRun{run}
}

func (f *FakeGitHub) RefreshPR() {
	for _, pr := range f.AllPRs() {
		if pr.Merged && f.MergedHead != "" {
			pr.Head.SHA = f.MergedHead
			continue
		}
		pr.Head.SHA = f.HeadOf(pr.Head.Ref)
	}
}

// AllPRs is every pull request, #7 first.
func (f *FakeGitHub) AllPRs() []*ops.PR {
	var all []*ops.PR
	if f.Pr != nil {
		all = append(all, f.Pr)
	}
	for n := 8; n < 8+len(f.Others); n++ {
		all = append(all, f.Others[n])
	}
	return all
}

// pullPath finds the number in /repos/acme/widgets/pulls/N[/...].
var pullPath = regexp.MustCompile(`^/repos/acme/widgets/pulls/(\d+)`)

// prOf is the pull request of number n; #7 is f.Pr.
func (f *FakeGitHub) prOf(n int) *ops.PR {
	if n == 7 {
		return f.Pr
	}
	return f.Others[n]
}

// newPR registers a pull request for the head branch: the first branch is #7 (a PR opened again
// for that branch replaces it), another branch gets the next number.
func (f *FakeGitHub) newPR(in CreatedPR) *ops.PR {
	pr := &ops.PR{Number: 7, State: "open", Title: in.Title, Body: in.Body, Head: ops.Ref{Ref: in.Head, SHA: f.HeadOf(in.Head)},
		Base: ops.Ref{Ref: in.Base}}
	if f.Pr == nil || f.Pr.Head.Ref == in.Head {
		f.Pr = pr
		return pr
	}
	pr.Number = 8 + len(f.Others)
	for n, o := range f.Others {
		if o.Head.Ref == in.Head {
			pr.Number = n
		}
	}
	f.Others[pr.Number] = pr
	return pr
}

// refused answers a request with the fault the test asked for, if any: no
// access to the repository, or the secondary rate limit.
func (f *FakeGitHub) refused(w http.ResponseWriter, r *http.Request, path string) bool {
	if f.NoAccess && strings.HasPrefix(path, "/repos/acme/widgets") {
		http.NotFound(w, r)
		return true
	}
	if f.SecondaryLimit > 0 && path != "/rate_limit" {
		f.SecondaryLimit--
		w.Header().Set("Retry-After", "60")
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"message":"You have exceeded a secondary rate limit. Please wait a few minutes before you try again.",` +
			`"documentation_url":"https://docs.github.com/rest/overview/rate-limits-for-the-rest-api#about-secondary-rate-limits"}`))
		return true
	}
	return false
}

func (f *FakeGitHub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.Mu.Lock()
	if f.BaseHang && strings.HasSuffix(r.URL.Path, "/actions/runs") && r.URL.Query().Get("head_sha") == "" {
		f.Requests = append(f.Requests, r.Method+" "+r.URL.Path)
		f.Mu.Unlock()
		<-r.Context().Done()
		return
	}
	defer f.Mu.Unlock()
	f.Requests = append(f.Requests, r.Method+" "+r.URL.Path)
	out := func(v any) { _ = json.NewEncoder(w).Encode(v) }
	const base = "/repos/acme/widgets"
	path, num := r.URL.Path, 7
	if m := pullPath.FindStringSubmatch(path); m != nil { // the cases below name #7; the number picks the pull request
		num, _ = strconv.Atoi(m[1])
		path = strings.Replace(path, "/pulls/"+m[1], "/pulls/7", 1)
	}
	if f.refused(w, r, path) {
		return
	}
	pr := f.prOf(num)
	if pr == nil && num != 7 {
		http.NotFound(w, r)
		return
	}
	if f.answerNoChecks(w, r.Method, path) {
		return
	}
	switch r.Method + " " + path {
	case "GET /rate_limit":
		out(map[string]any{"resources": map[string]any{
			"core":    map[string]any{"limit": 5000, "remaining": 5000, "reset": 1_800_003_600},
			"graphql": map[string]any{"limit": 5000, "remaining": 5000, "reset": 1_800_003_600}}})
	case "GET " + base + "/contents/.github/workflows": // OB-7: the project scans for secrets
		f.ListWorkflows(w, out)
	case "GET " + base + "/contents/": // the root listing behind a workflows 404 (D-633)
		out([]map[string]any{{"name": "README.md", "type": "file", "path": "README.md"}})
	case "GET " + base + "/contents/.github/workflows/secrets.yml":
		f.WorkflowFile(out, "secrets.yml", secretScanWorkflow)
	case "GET " + base + "/pulls":
		f.ListPulls(w, out)
	case "POST " + base + "/pulls":
		var in CreatedPR
		_ = json.NewDecoder(r.Body).Decode(&in)
		if tooLong(w, in.Title, in.Body) {
			return
		}
		f.Created = append(f.Created, in)
		created := f.newPR(in)
		w.WriteHeader(http.StatusCreated)
		out(created)
	case "PATCH " + base + "/pulls/7": // OP-16 the body, OP-13 the state
		f.patchPull(w, r, pr, out)
	case "GET " + base + "/pulls/7":
		f.RefreshPR()
		out(pr)
	case "PUT " + base + "/pulls/7/update-branch":
		if f.UpdateBranch == nil {
			w.WriteHeader(http.StatusUnprocessableEntity)
			_, _ = w.Write([]byte(`{"message":"merge conflict between base and head"}`))
			return
		}
		if err := f.UpdateBranch(pr.Head.Ref); err != nil {
			// GitHub's wording for branches that cannot be merged, whatever git said.
			w.WriteHeader(http.StatusUnprocessableEntity)
			_, _ = w.Write([]byte(`{"message":"merge conflict between base and head"}`))
			return
		}
		w.WriteHeader(http.StatusAccepted)
		out(map[string]string{"message": "Updating pull request branch."})
	case "PUT " + base + "/pulls/7/merge":
		var body map[string]string
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.Merges = append(f.Merges, body)
		f.RefreshPR()
		if f.MergeFail != nil {
			if status, msg := f.MergeFail(pr.Head.Ref); status > 0 {
				w.WriteHeader(status)
				_, _ = w.Write([]byte(`{"message":"` + msg + `"}`))
				return
			}
		}
		if body["sha"] != pr.Head.SHA { // GitHub pins the merge to the head sha
			w.WriteHeader(http.StatusConflict)
			_, _ = w.Write([]byte(`{"message":"Head branch was modified. Review and try the merge again."}`))
			return
		}
		pr.State, pr.Merged = "closed", true
		out(ops.MergeResult{SHA: f.MergeResult, Merged: true})
	case "GET " + base + "/actions/runs":
		if head := r.URL.Query().Get("head_sha"); head != "" {
			out(map[string]any{"workflow_runs": f.WorkflowRuns(head)})
			return
		}
		f.BasePerPage = r.URL.Query().Get("per_page")
		if f.BaseRuns == nil {
			out(map[string]any{"workflow_runs": []ops.Run{{ID: 1, Status: "completed", Conclusion: f.BaseConclusion,
				Event: "push", HeadBranch: "main"}}})
			return
		}
		raw, _ := json.Marshal(f.BaseRuns)
		etag := fmt.Sprintf(`"%x"`, sha256.Sum256(raw))
		w.Header().Set("ETag", etag)
		if r.Header.Get("If-None-Match") == etag {
			f.Revalidated++
			w.WriteHeader(http.StatusNotModified)
			return
		}
		out(map[string]any{"workflow_runs": f.BaseRuns})
	default:
		if name, ok := strings.CutPrefix(r.URL.Path, base+"/contents/.github/workflows/"); ok && f.Workflows[name] != "" {
			f.WorkflowFile(out, name, f.Workflows[name])
			return
		}
		f.ServeOther(w, r, base, out)
	}
}

// ListWorkflows serves the workflow directory: the secret scan and Workflows,
// or the failure WorkflowFail asks for.
func (f *FakeGitHub) ListWorkflows(w http.ResponseWriter, out func(any)) {
	switch f.WorkflowFail {
	case 0:
	case http.StatusForbidden:
		w.Header().Set("X-RateLimit-Remaining", "0")
		w.Header().Set("X-RateLimit-Reset", strconv.FormatInt(f.ResetUnix+3600, 10))
		w.WriteHeader(f.WorkflowFail)
		_, _ = w.Write([]byte(`{"message":"API rate limit exceeded"}`))
		return
	default:
		w.WriteHeader(f.WorkflowFail)
		_, _ = w.Write([]byte(`{"message":"workflow listing failed"}`))
		return
	}
	list := []map[string]any{}
	if !f.NoSecretScan {
		list = append(list, map[string]any{"name": "secrets.yml", "type": "file", "path": ".github/workflows/secrets.yml"})
	}
	for name := range f.Workflows {
		list = append(list, map[string]any{"name": name, "type": "file", "path": ".github/workflows/" + name})
	}
	out(list)
}

func (f *FakeGitHub) WorkflowFile(out func(any), name, text string) {
	out(map[string]any{"name": name, "type": "file", "encoding": "base64", "content": base64.StdEncoding.EncodeToString([]byte(text))})
}

func (f *FakeGitHub) Count(req string) int {
	f.Mu.Lock()
	defer f.Mu.Unlock()
	n := 0
	for _, r := range f.Requests {
		if r == req {
			n++
		}
	}
	return n
}

// Reruns is the number of OP-09 calls so far.
func (f *FakeGitHub) Reruns() int {
	f.Mu.Lock()
	defer f.Mu.Unlock()
	n := 0
	for _, r := range f.Requests {
		if strings.HasPrefix(r, "POST /repos/acme/widgets/actions/runs/") && strings.HasSuffix(r, "/rerun-failed-jobs") {
			n++
		}
	}
	return n
}

// Set runs fn with the fake locked (tests change its knobs between ticks).
func (f *FakeGitHub) Set(fn func()) {
	f.Mu.Lock()
	defer f.Mu.Unlock()
	fn()
}

// ServeOther routes the path-pattern endpoints (check runs, job logs, rerun).
func (f *FakeGitHub) ServeOther(w http.ResponseWriter, r *http.Request, base string, out func(any)) {
	switch {
	case strings.HasPrefix(r.URL.Path, base+"/commits/") && strings.HasSuffix(r.URL.Path, "/check-runs"):
		sha := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, base+"/commits/"), "/check-runs")
		out(map[string]any{"check_runs": f.CheckRuns(sha)})
	case strings.HasPrefix(r.URL.Path, base+"/actions/jobs/") && strings.HasSuffix(r.URL.Path, "/logs"):
		id, _ := strconv.ParseInt(strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, base+"/actions/jobs/"), "/logs"), 10, 64)
		if _, ok := f.Logs[id]; ok { // like GitHub: 302 to blob storage
			http.Redirect(w, r, "/blob-logs/"+strconv.FormatInt(id, 10), http.StatusFound)
			return
		}
		http.NotFound(w, r)
	case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, base+"/actions/jobs/"):
		id, _ := strconv.ParseInt(strings.TrimPrefix(r.URL.Path, base+"/actions/jobs/"), 10, 64)
		if _, ok := f.Jobs[id]; !ok {
			http.NotFound(w, r)
			return
		}
		out(f.job(id))
	case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, base+"/actions/runs/") && strings.HasSuffix(r.URL.Path, "/jobs"):
		f.listJobs(r.URL.Path, base, out)
	case strings.HasPrefix(r.URL.Path, base+"/check-runs/") && strings.HasSuffix(r.URL.Path, "/annotations"):
		id, _ := strconv.ParseInt(strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, base+"/check-runs/"), "/annotations"), 10, 64)
		list := []map[string]any{}
		if a := f.Jobs[id].Annotation; a != "" {
			list = append(list, map[string]any{"annotation_level": "failure", "message": a})
		}
		out(list)
	case strings.HasPrefix(r.URL.Path, "/blob-logs/"):
		id, _ := strconv.ParseInt(strings.TrimPrefix(r.URL.Path, "/blob-logs/"), 10, 64)
		if text, ok := f.Logs[id]; ok {
			_, _ = w.Write([]byte(text))
			return
		}
		http.NotFound(w, r)
	case r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, base+"/actions/runs/") && strings.HasSuffix(r.URL.Path, "/rerun-failed-jobs"):
		if f.RerunStatus != 0 {
			w.WriteHeader(f.RerunStatus)
			_, _ = w.Write([]byte(`{"message":"This workflow run cannot be retried"}`))
			return
		}
		for _, h := range f.Heads {
			if h.Phase == 1 && !h.Fixed { // the failed jobs start again; the old check run lingers
				h.Attempt++
				h.Phase = -1
				h.lag = f.RerunLag
			}
		}
		w.WriteHeader(http.StatusCreated)
	case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, base+"/git/refs/heads/"): // OP-14
		f.DeletedBranches = append(f.DeletedBranches, strings.TrimPrefix(r.URL.Path, base+"/git/refs/heads/"))
		w.WriteHeader(http.StatusNoContent)
	case r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, base+"/issues/") && strings.HasSuffix(r.URL.Path, "/comments"):
		var in struct {
			Body string `json:"body"`
		}
		_ = json.NewDecoder(r.Body).Decode(&in)
		if tooLong(w, "", in.Body) {
			return
		}
		f.Comments = append(f.Comments, in.Body)
		w.WriteHeader(http.StatusCreated)
		out(map[string]any{"id": len(f.Comments), "body": in.Body})
	default:
		http.NotFound(w, r)
	}
}

// tooLong answers 422 like GitHub for a title over 256 or a body over 65536
// characters and reports whether it did (D-196).
func tooLong(w http.ResponseWriter, title, body string) bool {
	field, max := "", 0
	switch {
	case utf8.RuneCountInString(title) > 256:
		field, max = "title", 256
	case utf8.RuneCountInString(body) > 65536:
		field, max = "body", 65536
	default:
		return false
	}
	w.WriteHeader(http.StatusUnprocessableEntity)
	_, _ = w.Write([]byte(`{"message":"Validation Failed","errors":[{"resource":"PullRequest","code":"custom","field":"` + field +
		`","message":"` + field + ` is too long (maximum is ` + strconv.Itoa(max) + ` characters)"}]}`))
	return true
}

// ListPulls serves GET /pulls, or a rate-limit refusal when limited.
func (f *FakeGitHub) ListPulls(w http.ResponseWriter, out func(any)) {
	if f.Limited {
		w.Header().Set("X-RateLimit-Remaining", "0")
		w.Header().Set("X-RateLimit-Reset", strconv.FormatInt(f.ResetUnix+3600, 10))
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"message":"API rate limit exceeded"}`))
		return
	}
	list := []ops.PR{}
	f.RefreshPR()
	for _, pr := range f.AllPRs() {
		if pr.State == "open" {
			list = append(list, *pr)
		}
	}
	out(list)
}

func NewFakeGitHub(t *testing.T, headOf func(string) string) (*FakeGitHub, string) {
	t.Helper()
	f := &FakeGitHub{HeadOf: headOf, BaseConclusion: "success", MergeResult: "m3rged",
		Heads: map[string]*CiHead{}, Logs: map[int64]string{}, Jobs: map[int64]CiOutcome{}, Others: map[int]*ops.PR{}}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	return f, srv.URL
}

// patchPull edits the body and the state of the pull request (OP-16, OP-13).
func (f *FakeGitHub) patchPull(w http.ResponseWriter, r *http.Request, pr *ops.PR, out func(any)) {
	var in struct {
		Body  *string `json:"body"`
		State *string `json:"state"`
	}
	_ = json.NewDecoder(r.Body).Decode(&in)
	if in.Body != nil && tooLong(w, "", *in.Body) {
		return
	}
	if pr != nil && in.Body != nil {
		pr.Body = *in.Body
	}
	if pr != nil && in.State != nil {
		pr.State = *in.State
	}
	out(pr)
}
