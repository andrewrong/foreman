package services

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/procid"
	"github.com/andrewrong/foreman/internal/testkit"
)

// pruneFixture is a service dir with releases oldest..newest (stamped in that
// order) and current pointing at the newest.
func pruneFixture(t *testing.T, keep int, shas ...string) *Service {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for i, sha := range shas {
		testkit.WriteFile(t, filepath.Join(dir, "releases", sha, "bin", "foreman"), "x")
		testkit.WriteFile(t, filepath.Join(dir, "releases", sha, StampFile), fmt.Sprint(i+1))
	}
	if err := os.Symlink(filepath.Join("releases", shas[len(shas)-1]), filepath.Join(dir, "current")); err != nil {
		t.Fatal(err)
	}
	return &Service{Name: "svc", Dir: dir, Keep: keep}
}

func releasesOf(t *testing.T, s *Service) string {
	t.Helper()
	ents, err := os.ReadDir(filepath.Join(s.Dir, "releases"))
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range ents {
		out = append(out, e.Name())
	}
	return strings.Join(out, ",")
}

type logs []string

func (l *logs) logf(f string, a ...any) { *l = append(*l, fmt.Sprintf(f, a...)) }

// test:keeper-prune-keeps-release-in-use (D-548): a release holding the
// executable of a live process survives the pass, however the process names it
// (through the current link, relative), is logged with its pid, and goes in a
// later pass once nothing runs from it. The retention count is unchanged.
func TestKeeperPruneKeepsReleaseInUse(t *testing.T) {
	t.Parallel()
	s := pruneFixture(t, 1, "aaa", "bbb", "ccc", "ddd")
	alias := filepath.Join(t.TempDir(), "alias")
	if err := os.Symlink(filepath.Join(s.Dir, "releases"), alias); err != nil {
		t.Fatal(err)
	}
	running := []procid.Proc{
		{Pid: 41, Exe: filepath.Join(alias, "aaa", "bin", "foreman")},              // through a symlink
		{Pid: 42, Exe: filepath.Join(s.Dir, "releases", "bbbx", "bin", "foreman")}, // a sibling prefix, not bbb
		{Pid: 43, Exe: "/usr/bin/true"},
	}
	var l logs
	PruneReleases(s, func() ([]procid.Proc, error) { return running, nil }, l.logf)
	if got := releasesOf(t, s); got != "aaa,ddd" {
		t.Fatalf("releases = %s, want the in-use aaa and the newest ddd", got)
	}
	if len(l) != 1 || !strings.Contains(l[0], "aaa") || !strings.Contains(l[0], "41") || !strings.Contains(l[0], "svc") {
		t.Fatalf("log = %q, want one line naming svc, aaa and pid 41", l)
	}

	l = nil
	PruneReleases(s, func() ([]procid.Proc, error) { return nil, nil }, l.logf)
	if got := releasesOf(t, s); got != "ddd" {
		t.Fatalf("after the process ended: releases = %s, want only ddd", got)
	}
	if len(l) != 0 {
		t.Fatalf("log = %q, want nothing", l)
	}
}

// test:keeper-prune-skips-when-in-use-unknown (D-548): when the processes
// cannot be listed nothing is deleted and one line says why.
func TestKeeperPruneSkipsWhenInUseUnknown(t *testing.T) {
	t.Parallel()
	s := pruneFixture(t, 1, "aaa", "bbb", "ccc")
	var l logs
	PruneReleases(s, func() ([]procid.Proc, error) { return nil, fmt.Errorf("no process table") }, l.logf)
	if got := releasesOf(t, s); got != "aaa,bbb,ccc" {
		t.Fatalf("releases = %s, want all kept", got)
	}
	if len(l) != 1 || !strings.Contains(l[0], "no process table") {
		t.Fatalf("log = %q, want one line with the reason", l)
	}
	// Nothing to delete: the table is not even asked, no line.
	l = nil
	s2 := pruneFixture(t, 3, "aaa", "bbb")
	PruneReleases(s2, func() ([]procid.Proc, error) { return nil, fmt.Errorf("boom") }, l.logf)
	if len(l) != 0 {
		t.Fatalf("log = %q, want none when nothing is to be pruned", l)
	}
}
