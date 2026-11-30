package session

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestTrailerCommitsReadsReqTrailers(t *testing.T) {
	ctx := context.Background()
	r := newRunner(t)
	remote := seedRemote(t, r)
	work := filepath.Join(t.TempDir(), "w")
	must(r.Run(ctx, "", "clone", remote, work))
	commit := func(name, msg string) {
		mustErr(t, os.WriteFile(filepath.Join(work, name), []byte(name), 0o600))
		must(r.Run(ctx, work, "add", "-A"))
		must(r.Run(ctx, work, "commit", "-m", msg))
	}
	commit("one", "first change\n\nReq: R-p-1")
	commit("two", "no trailer, Req: R-p-9 only in the subject")
	commit("three", "third\n\nSigned-off-by: someone\nreq: R-p-2\nReq: R-p-3")
	must(r.Run(ctx, work, "push", "origin", "HEAD:refs/heads/main"))
	m, err := CloneMirror(ctx, r, filepath.Join(t.TempDir(), "mirror.git"), remote)
	mustErr(t, err)
	got, err := m.TrailerCommits(ctx, "main", "Req", 100)
	mustErr(t, err)
	if len(got) != 2 {
		t.Fatalf("commits with a Req trailer = %d, want 2: %+v", len(got), got)
	}
	if want := []string{"R-p-2", "R-p-3"}; len(got[0].Values) != 2 || got[0].Values[0] != want[0] || got[0].Values[1] != want[1] {
		t.Fatalf("newest commit values = %v, want %v", got[0].Values, want)
	}
	if got[1].Values[0] != "R-p-1" || got[1].At.IsZero() {
		t.Fatalf("older commit = %+v", got[1])
	}
	if _, err := m.TrailerCommits(ctx, "main", "Req", 0); err == nil {
		t.Fatal("limit 0 accepted")
	}
	if _, err := m.TrailerCommits(ctx, "no-such-branch", "Req", 10); err == nil {
		t.Fatal("missing branch accepted")
	}
}
