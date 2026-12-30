package ops

import (
	"context"
	"encoding/base64"
	"testing"
)

// OP-15 reads the workflow files of the default branch; a repository without
// the directory has none (not an error) as long as its root can be listed at
// the ref (D-633); a failing read is an error, so OB-7 never passes on a guess.
func TestForgeWorkflowsRead(t *testing.T) {
	t.Parallel()
	r := newRig(t, false)
	body := base64.StdEncoding.EncodeToString([]byte("on: push\n"))
	r.f.routes["GET /repos/acme/widgets/contents/.github/workflows"] = route{body: `[
		{"name":"scan.yml","type":"file","path":".github/workflows/scan.yml"},
		{"name":"notes.md","type":"file","path":".github/workflows/notes.md"},
		{"name":"sub","type":"dir","path":".github/workflows/sub"}]`}
	r.f.routes["GET /repos/acme/widgets/contents/.github/workflows/scan.yml"] = route{body: `{"name":"scan.yml","type":"file","encoding":"base64","content":"` + body + `"}`}
	got, err := r.o.WorkflowsRead(context.Background(), call(), repo(), "main")
	if err != nil || len(got) != 1 || got["scan.yml"] != "on: push\n" {
		t.Fatalf("workflows = %v, %v; want only scan.yml with its text", got, err)
	}
	if n := r.f.count("GET /repos/acme/widgets/contents/.github/workflows?ref=main"); n != 1 {
		t.Errorf("listing calls with ref=main: %d, want 1 (log %v)", n, r.f.log)
	}

	// no directory in a readable repository: 404, and the root lists
	r.f.routes = map[string]route{"GET /repos/acme/widgets/contents/": {body: `[{"name":"README.md","type":"file","path":"README.md"}]`}}
	got, err = r.o.WorkflowsRead(context.Background(), call(), repo(), "main")
	if err != nil || len(got) != 0 {
		t.Fatalf("no .github/workflows: %v, %v; want an empty result", got, err)
	}
	if n := r.f.count("GET /repos/acme/widgets/contents/?ref=main"); n != 1 {
		t.Errorf("root listing calls with ref=main: %d, want 1 (log %v)", n, r.f.log)
	}
	r.f.routes["GET /repos/acme/widgets/contents/.github/workflows"] = route{status: 500, body: `{"message":"boom"}`}
	if _, err := r.o.WorkflowsRead(context.Background(), call(), repo(), "main"); err == nil {
		t.Fatal("a server error must be an error")
	}
}

// GitHub answers 404 for a private repository the token cannot read and for a
// missing branch too: that is a failed read, never "no workflows" (D-633).
func TestForgeWorkflowsReadUnreadableRepo(t *testing.T) {
	t.Parallel()
	r := newRig(t, false) // every route answers 404
	got, err := r.o.WorkflowsRead(context.Background(), call(), repo(), "main")
	if err == nil || got != nil {
		t.Fatalf("unreadable repository: %v, %v; want an error and no result", got, err)
	}
}
