package lifecycle

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/spec/validate"
)

// test:inbox-rejects-local-env-acceptance (D-296): a draft dropped into the inbox
// whose verify=command item needs a build tag the project's L0 does not run is
// rejected with the item, the dependency and the way out (verify=ci naming the CI
// job); the same item as verify=ci is submitted, and a plain go test command is
// not touched.
func TestInboxRejectsLocalEnvAcceptance(t *testing.T) {
	e := newInboxEnv(t)
	e.s.d.L0Env = func(project string) validate.LocalEnv {
		if project != "p" {
			t.Errorf("L0Env asked for project %q, want p", project)
		}
		return validate.LocalEnv{L0: "go test ./..."}
	}
	ctx := context.Background()
	acc := func(d map[string]any) map[string]any {
		return d["spec"].(map[string]any)["outcome"].([]any)[0].(map[string]any)
	}
	pg := inboxDraft("R-p-1", "s")
	acc(pg)["verify"], acc(pg)["verify_detail"] = "command", "go test -tags pg ./store/..."
	putInbox(t, e.home, "pg.json", pg)
	ci := inboxDraft("R-p-2", "s")
	acc(ci)["verify"], acc(ci)["verify_detail"] = "ci", "test-pg: needs a real postgres"
	delete(acc(ci), "sandbox_ok")
	putInbox(t, e.home, "ci.json", ci)
	plain := inboxDraft("R-p-3", "s")
	acc(plain)["verify"], acc(plain)["verify_detail"] = "command", "go test ./calc/..."
	putInbox(t, e.home, "plain.json", plain)
	for range 3 {
		if _, err := e.s.Inbox(ctx); err != nil {
			t.Fatal(err)
		}
	}
	txt, err := os.ReadFile(filepath.Join(InboxDir(e.home), "rejected", "pg.json.err.txt"))
	if err != nil {
		t.Fatalf("pg draft not rejected: %v (rejected: %s, done: %s)", err, listDir(t, filepath.Join(InboxDir(e.home), "rejected")), listDir(t, filepath.Join(InboxDir(e.home), "done")))
	}
	if !strings.Contains(string(txt), "E-ACC.local_env") || !strings.Contains(string(txt), "A1") || !strings.Contains(string(txt), "build tag pg") || !strings.Contains(string(txt), "verify=ci") {
		t.Errorf("rejection lacks item, dependency or the way out: %s", txt)
	}
	for _, id := range []string{"R-p-2", "R-p-3"} {
		var n int
		e.row(`SELECT COUNT(*) FROM requirements WHERE id = '`+id+`'`, &n)
		if n != 1 {
			t.Errorf("%s was not submitted: %s", id, listDir(t, filepath.Join(InboxDir(e.home), "rejected")))
		}
	}
}
