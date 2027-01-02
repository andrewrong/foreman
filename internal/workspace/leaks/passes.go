package leaks

import (
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"slices"
	"sync"

	"github.com/andrewrong/privguard"
)

// Whole is Commits over every commit of base..head, those GitHub already has
// included: before a merge, one made outside foreman was never looked at
// (D-740). Whose a commit is, and the signature GitHub puts on its own, refuse
// nothing there.
func Whole(ctx context.Context, gate privguard.PushGate, dir, base, head string) ([]privguard.Finding, error) {
	found, err := Commits(ctx, gate, nil, dir, head, "^"+base)
	return slices.DeleteFunc(found, func(f privguard.Finding) bool { return f.Kind == "commit-header" }), err
}

// Passes remembers the heads a scan let through, in memory: a restart scans
// once more.
type Passes struct{ passed sync.Map }

// Run runs scan over base..head. Before a merge, a head that passed with the
// same word lists is not scanned again; only Whole, which is cheap and which
// the scan before a push does not cover, looks at it.
func (p *Passes) Run(ctx context.Context, gate privguard.PushGate, dir, base, head string, merge bool, scan func() error) error {
	key := passKey(gate, base, head)
	if _, ok := p.passed.Load(key); ok && merge {
		found, err := Whole(ctx, gate, dir, base, head)
		if err == nil && len(found) > 0 {
			err = &privguard.Refusal{Findings: found}
		}
		return err
	}
	err := scan()
	if err == nil {
		p.passed.Store(key, true)
	}
	return err
}

// passKey names a scan by the commits and the word lists; the scanners are this
// binary's. A list that cannot be read fails the scan itself. The approved
// images only let more through and are read inside the scan, under its limit.
func passKey(gate privguard.PushGate, base, head string) string {
	h := sha256.New()
	for _, path := range []string{gate.TermsPath, gate.ProjectTermsPath} {
		list, _ := os.ReadFile(path)
		fmt.Fprintf(h, "%d:%s", len(list), list)
	}
	return fmt.Sprintf("%s..%s %x", base, head, h.Sum(nil))
}
