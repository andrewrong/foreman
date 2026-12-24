package draft

import (
	"bytes"
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/spec/validate"
)

const pngBytes = "\x89PNG\r\n\x1a\nnot a real image, bytes only"

// designDraft writes a draft with two design files into a fresh directory and
// returns the draft's path and directory.
func designDraft(t *testing.T) (string, string) {
	t.Helper()
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "design"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "design", "home.html"), []byte("<html><body>home</body></html>"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "design", "home.png"), []byte(pngBytes), 0o644); err != nil {
		t.Fatal(err)
	}
	m := skillExample(t, "example-draft.json")
	m["req_id"] = "R-foreman-1"
	for _, o := range m["spec"].(map[string]any)["outcome"].([]any) {
		if o := o.(map[string]any); o["verify"] == "command" {
			o["verify_detail"] = "true"
		}
	}
	m["design"] = []any{
		map[string]any{"path": "design/home.html", "note": "design source"},
		map[string]any{"path": "design/home.png", "note": "home page at 1280x800"},
	}
	return writeDraft(t, dir, "draft.json", m), dir
}

// test:draft-design-files-checked (D-524): draft check reads the attached
// files next to the draft; a missing file, one over the size cap and a link
// that leaves the draft's directory each reject with their own code and a hint.
func TestDraftDesignFilesChecked(t *testing.T) {
	t.Setenv("FOREMAN_HOME", "")
	p, dir := designDraft(t)
	if code, out, _ := draftCheck(t, p); code != 0 || strings.Contains(out, "E-SPEC.design") {
		t.Fatalf("valid design: code %d, %q", code, out)
	}
	if err := os.Remove(filepath.Join(dir, "design", "home.png")); err != nil {
		t.Fatal(err)
	}
	code, out, _ := draftCheck(t, p)
	if code != 1 || !strings.Contains(out, "E-SPEC.design.file") || !strings.Contains(out, "hint: ") || strings.Contains(out, "hint: see skills") {
		t.Fatalf("missing file: code %d, %q", code, out)
	}
	big := make([]byte, validate.MaxDesignFile+1)
	if err := os.WriteFile(filepath.Join(dir, "design", "home.png"), big, 0o644); err != nil {
		t.Fatal(err)
	}
	if code, out, _ := draftCheck(t, p); code != 1 || !strings.Contains(out, "E-SPEC.design.size") {
		t.Fatalf("oversize: code %d, %q", code, out)
	}
	outside := filepath.Join(t.TempDir(), "secret.png")
	if err := os.WriteFile(outside, []byte(pngBytes), 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "design", "home.png")
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}
	if code, out, _ := draftCheck(t, p); code != 1 || !strings.Contains(out, "E-SPEC.design.path") {
		t.Fatalf("link out of the draft directory: code %d, %q", code, out)
	}
}

// test:draft-submit-stores-design (D-524): submit copies the files into the
// requirement's store under the home, byte for byte, and the inbox keeps the
// design list in the stored requirement; a draft that fails the check stores
// nothing.
func TestDraftSubmitStoresDesign(t *testing.T) {
	e := newSubmitEnv(t)
	p, dir := designDraft(t)
	if err := os.Remove(filepath.Join(dir, "design", "home.png")); err != nil {
		t.Fatal(err)
	}
	if code, out := e.submit(p); code != 1 {
		t.Fatalf("a missing file must reject: code %d, %q", code, out)
	}
	if _, err := os.Stat(filepath.Join(e.home, "attach", "R-foreman-1")); !os.IsNotExist(err) {
		t.Fatalf("a rejected draft stored files: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "design", "home.png"), []byte(pngBytes), 0o644); err != nil {
		t.Fatal(err)
	}
	if code, out := e.submit(p); code != 0 {
		t.Fatalf("submit: code %d, %q", code, out)
	}
	if _, err := e.inbox.Inbox(context.Background()); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(e.home, "attach", "R-foreman-1", "home.png"))
	if err != nil || !bytes.Equal(got, []byte(pngBytes)) {
		t.Fatalf("stored screenshot: %q, %v", got, err)
	}
	html, err := os.ReadFile(filepath.Join(e.home, "attach", "R-foreman-1", "home.html"))
	if err != nil || !strings.Contains(string(html), "<body>home</body>") {
		t.Fatalf("stored source: %q, %v", html, err)
	}
	var first, note string
	if err := e.db.Read(context.Background(), func(tx *sql.Tx) error {
		return tx.QueryRow(`SELECT json_extract(spec, '$.design[0].path'), json_extract(spec, '$.design[1].note') FROM requirements WHERE id = 'R-foreman-1'`).Scan(&first, &note)
	}); err != nil || first != "design/home.html" || note != "home page at 1280x800" {
		t.Fatalf("stored design %q %q, %v", first, note, err)
	}
	// A second submit of the same id is refused and must not touch the files.
	if err := os.WriteFile(filepath.Join(dir, "design", "home.png"), []byte("other"), 0o644); err != nil {
		t.Fatal(err)
	}
	if code, _ := e.submit(p); code == 0 {
		t.Fatal("a used id was accepted again")
	}
	got, _ = os.ReadFile(filepath.Join(e.home, "attach", "R-foreman-1", "home.png"))
	if !bytes.Equal(got, []byte(pngBytes)) {
		t.Fatalf("a refused submit replaced the stored file: %q", got)
	}
}

// test:draft-submit-attachments-from-window (D-526): a requirement window can
// write the inbox and nothing else under the home, so submit must not create
// attach/ or touch any other home directory: the files travel in a staging
// directory in the inbox, the draft appears after them, and the daemon (which
// owns the home) moves them to attach/<req_id>. The home here is read-only
// except inbox/, as under the window profile.
func TestDraftSubmitAttachmentsFromWindow(t *testing.T) {
	e := newSubmitEnv(t)
	p, _ := designDraft(t)
	if err := os.MkdirAll(filepath.Join(e.home, "inbox"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(e.home, 0o500); err != nil {
		t.Fatal(err)
	}
	locked := true
	unlock := func() {
		if locked {
			locked = false
			os.Chmod(e.home, 0o700)
		}
	}
	t.Cleanup(unlock)
	if f, err := os.Create(filepath.Join(e.home, "probe")); err == nil { // running as a user the mode does not bind
		f.Close()
		t.Skip("the home is writable despite mode 0500")
	}
	if code, out := e.submit(p); code != 0 {
		t.Fatalf("submit from a window: code %d, %q", code, out)
	}
	if _, err := os.Stat(filepath.Join(e.home, "attach")); !os.IsNotExist(err) {
		t.Fatalf("submit touched attach/ in the home: %v", err)
	}
	if _, err := os.Stat(filepath.Join(e.home, "inbox", "R-foreman-1.json")); err != nil {
		t.Fatalf("draft not in the inbox: %v", err)
	}
	staged, err := os.ReadFile(filepath.Join(StageDir(e.home, "R-foreman-1"), "home.png"))
	if err != nil || !bytes.Equal(staged, []byte(pngBytes)) {
		t.Fatalf("staged screenshot: %q, %v", staged, err)
	}
	unlock() // the daemon is not sandboxed
	if _, err := e.inbox.Inbox(context.Background()); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(AttachRoot(e.home), "R-foreman-1", "home.png"))
	if err != nil || !bytes.Equal(got, []byte(pngBytes)) {
		t.Fatalf("stored screenshot where sessions read it: %q, %v", got, err)
	}
	if _, err := os.Stat(StageDir(e.home, "R-foreman-1")); !os.IsNotExist(err) {
		t.Fatalf("staging left behind: %v", err)
	}
}

// test:draft-submit-refused-leaves-no-staging (D-526): a delivery the inbox
// refuses (the id is pending) removes what it staged and leaves the pending
// draft's own staging alone.
func TestDraftSubmitRefusedLeavesNoStaging(t *testing.T) {
	e := newSubmitEnv(t)
	p, dir := designDraft(t)
	if code, out := e.submit(p); code != 0 {
		t.Fatalf("first submit: code %d, %q", code, out)
	}
	if err := os.WriteFile(filepath.Join(dir, "design", "home.png"), []byte("other"), 0o644); err != nil {
		t.Fatal(err)
	}
	if code, _ := e.submit(p); code == 0 {
		t.Fatal("a pending id was delivered twice")
	}
	got, err := os.ReadFile(filepath.Join(StageDir(e.home, "R-foreman-1"), "home.png"))
	if err != nil || !bytes.Equal(got, []byte(pngBytes)) {
		t.Fatalf("the pending draft's staging was replaced: %q, %v", got, err)
	}
	es, _ := os.ReadDir(filepath.Join(e.home, "inbox"))
	for _, en := range es {
		if strings.HasPrefix(en.Name(), ".stage-") {
			t.Fatalf("a failed submit left %s behind", en.Name())
		}
	}
}

// A part's design files travel with a bundle like a plain draft's (D-593 1,
// D-526): draft check reads them next to the draft, submit stages them, and
// the daemon stores them under attach/<req_id> where the sessions read them
// while the part's own design list stays in the stored Spec.Parts.
func TestDraftSubmitStoresBundleDesign(t *testing.T) {
	e := newSubmitEnv(t)
	_, dir := designDraft(t)
	m := skillExample(t, "example-bundle.json")
	m["req_id"] = "R-foreman-1"
	parts := m["parts"].([]any)
	for _, p := range parts {
		for _, o := range p.(map[string]any)["spec"].(map[string]any)["outcome"].([]any) {
			if o := o.(map[string]any); o["verify"] == "command" {
				o["verify_detail"] = "true"
			}
		}
	}
	parts[1].(map[string]any)["design"] = []any{
		map[string]any{"path": "design/home.html", "note": "design source"},
		map[string]any{"path": "design/home.png", "note": "home page at 1280x800"},
	}
	p := writeDraft(t, dir, "bundle.json", m)
	if err := os.Remove(filepath.Join(dir, "design", "home.png")); err != nil {
		t.Fatal(err)
	}
	if code, out := e.submit(p); code != 1 || !strings.Contains(out, "E-SPEC.design.file") {
		t.Fatalf("a missing design file of a part must reject: code %d, %q", code, out)
	}
	if err := os.WriteFile(filepath.Join(dir, "design", "home.png"), []byte(pngBytes), 0o644); err != nil {
		t.Fatal(err)
	}
	if code, out := e.submit(p); code != 0 {
		t.Fatalf("submit: code %d, %q", code, out)
	}
	if _, err := e.inbox.Inbox(context.Background()); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(e.home, "attach", "R-foreman-1", "home.png"))
	if err != nil || !bytes.Equal(got, []byte(pngBytes)) {
		t.Fatalf("stored screenshot: %q, %v", got, err)
	}
	var note string
	if err := e.db.Read(context.Background(), func(tx *sql.Tx) error {
		return tx.QueryRow(`SELECT json_extract(spec, '$.parts[1].design[1].note') FROM requirements WHERE id = 'R-foreman-1'`).Scan(&note)
	}); err != nil || note != "home page at 1280x800" {
		t.Fatalf("stored part design note %q, %v", note, err)
	}
}

// draft check reports a bundle over the cap with the inbox's own message, and
// reads the parts of a good one without complaint (D-593 4, 8).
func TestDraftCheckBundle(t *testing.T) {
	t.Setenv("FOREMAN_HOME", "")
	m := skillExample(t, "example-bundle.json")
	if code, out, errb := draftCheck(t, writeDraft(t, t.TempDir(), "ok.json", m)); code != 0 {
		t.Fatalf("example bundle: code %d, %q %q", code, out, errb)
	}
	parts := m["parts"].([]any)
	for len(parts) <= validate.MaxBundleParts {
		parts = append(parts, parts[0])
	}
	m["parts"] = parts
	code, out, _ := draftCheck(t, writeDraft(t, t.TempDir(), "big.json", m))
	if code != 1 || !strings.Contains(out, "MaxBundleParts") {
		t.Fatalf("over the cap: code %d, %q", code, out)
	}
}
