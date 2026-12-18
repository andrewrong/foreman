package draft

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/spec/validate"
)

const attachPNG = "\x89PNG\r\n\x1a\nbytes only"

// putStaged writes what a window's submit leaves in the inbox: the draft
// naming names under design/, and the staged files (none for a nil stage).
func (e *submitEnv) putStaged(reqID string, names []string, stage map[string]string) {
	e.t.Helper()
	m := skillExample(e.t, "example-draft.json")
	m["req_id"] = reqID
	for _, o := range m["spec"].(map[string]any)["outcome"].([]any) {
		if o := o.(map[string]any); o["verify"] == "command" {
			o["verify_detail"] = "true"
		}
	}
	var files []any
	for _, n := range names {
		files = append(files, map[string]any{"path": "design/" + n, "note": "file " + n})
	}
	m["design"] = files
	raw, err := json.Marshal(m)
	if err != nil {
		e.t.Fatal(err)
	}
	inbox := filepath.Join(e.home, "inbox")
	if err := os.MkdirAll(inbox, 0o700); err != nil {
		e.t.Fatal(err)
	}
	if stage != nil {
		if err := os.MkdirAll(StageDir(e.home, reqID), 0o700); err != nil {
			e.t.Fatal(err)
		}
	}
	for n, b := range stage {
		if err := os.WriteFile(filepath.Join(StageDir(e.home, reqID), n), []byte(b), 0o600); err != nil {
			e.t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(inbox, reqID+".json"), raw, 0o600); err != nil {
		e.t.Fatal(err)
	}
}

// rejectedWith is the .err.txt of the rejected draft of reqID.
func (e *submitEnv) rejectedWith(reqID string) string {
	e.t.Helper()
	b, err := os.ReadFile(filepath.Join(e.home, "inbox", "rejected", reqID+".json.err.txt"))
	if err != nil {
		e.t.Fatalf("draft %s not rejected: %v", reqID, err)
	}
	return string(b)
}

func (e *submitEnv) noFiles(reqID string) {
	e.t.Helper()
	for _, p := range []string{StageDir(e.home, reqID), filepath.Join(AttachRoot(e.home), reqID)} {
		if _, err := os.Lstat(p); !os.IsNotExist(err) {
			e.t.Fatalf("%s must not exist: %v", p, err)
		}
	}
}

func homeFiles() []string { return []string{"home.html", "home.png"} }

// test:inbox-moves-staged-attachments (D-526): a draft with design files is
// accepted from the inbox only with the staged copy next to it; the daemon
// moves the files to attach/<req_id> (where the session copy reads them) and
// the staging directory is gone.
func TestInboxMovesStagedAttachments(t *testing.T) {
	e := newSubmitEnv(t)
	e.putStaged("R-foreman-1", homeFiles(), map[string]string{"home.html": "<html>home</html>", "home.png": attachPNG})
	if _, err := e.inbox.Inbox(context.Background()); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(AttachRoot(e.home), "R-foreman-1", "home.png"))
	if err != nil || string(got) != attachPNG {
		t.Fatalf("stored screenshot %q, %v", got, err)
	}
	if _, err := os.Stat(filepath.Join(e.home, "inbox", "done", "R-foreman-1.json")); err != nil {
		t.Fatalf("draft not accepted: %v", err)
	}
	if _, err := os.Lstat(StageDir(e.home, "R-foreman-1")); !os.IsNotExist(err) {
		t.Fatalf("the staging directory outlived the acceptance: %v", err)
	}
}

// test:inbox-rejects-bad-attachments (D-526): the inbox is written by sandboxed
// peers, so the daemon re-checks what it moves: a missing staged copy, a file
// the draft does not list, a wrong type, an oversize file, files over the total
// cap, a link in place of a file and a draft that is itself rejected all end in
// inbox/rejected/ with nothing left under the inbox or attach/.
func TestInboxRejectsBadAttachments(t *testing.T) {
	outside := filepath.Join(t.TempDir(), "secret.png")
	if err := os.WriteFile(outside, []byte(attachPNG), 0o600); err != nil {
		t.Fatal(err)
	}
	big := strings.Repeat("a", validate.MaxDesignFile)
	cases := []struct {
		name  string
		id    string
		names []string
		stage map[string]string
		link  bool
		want  string
	}{
		{"missing", "R-foreman-1", homeFiles(), nil, false, "E-SPEC.design.file"},
		{"extra file", "R-foreman-1", homeFiles(), map[string]string{"home.html": "x", "home.png": attachPNG, "evil.sh": "#!/bin/sh"}, false, "evil.sh"},
		{"wrong type", "R-foreman-1", homeFiles(), map[string]string{"home.html": "x", "home.sh": attachPNG}, false, "home.sh"},
		{"oversize", "R-foreman-1", homeFiles(), map[string]string{"home.html": "x", "home.png": big + "a"}, false, "E-SPEC.design.size"},
		{"total over", "R-foreman-1", []string{"a.png", "b.png", "c.png", "d.png", "e.png"},
			map[string]string{"a.png": big, "b.png": big, "c.png": big, "d.png": big, "e.png": "x"}, false, "files total"},
		{"link", "R-foreman-1", homeFiles(), map[string]string{"home.html": "x"}, true, "E-SPEC.design.path"},
		{"draft itself rejected", "R-nope-1", homeFiles(), map[string]string{"home.html": "x", "home.png": attachPNG}, false, "R-nope-1"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := newSubmitEnv(t)
			e.putStaged(c.id, c.names, c.stage)
			if c.link {
				if err := os.Symlink(outside, filepath.Join(StageDir(e.home, c.id), "home.png")); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := e.inbox.Inbox(context.Background()); err != nil {
				t.Fatal(err)
			}
			if why := e.rejectedWith(c.id); !strings.Contains(why, c.want) {
				t.Fatalf("reasons %q lack %q", why, c.want)
			}
			e.noFiles(c.id)
		})
	}
}
