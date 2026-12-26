package privguard

import "context"

// ScanPublication judges a local repository as a first publication: nothing of
// it is on a remote yet, so the whole tree at HEAD (as ScanTree sees it) and
// every commit from the root to the tip of every local branch and HEAD (added
// lines, files, author and committer identity, messages; as PushGate sees a
// range) must be clean. A value deleted from the tree is still in the history
// that would be pushed, so the commits are scanned on their own.
//
// approved are the project's approved images (D-636).
//
// terms is the owner's list (global plus the project's). No inline allow
// markers are honoured: there is no earlier state of the repository to
// register their reasons in. Findings name path:line for the tree and
// path@<short id>:line or commit:<id> for the history; they never hold the
// matched text.
func ScanPublication(ctx context.Context, dir string, terms []string, approved ...ApprovedImage) ([]Finding, error) {
	out, err := ScanTreeHits(ctx, dir, "HEAD", terms)
	if err != nil {
		return nil, err
	}
	sc, err := New(Config{Literals: terms, Approved: approved})
	if err != nil {
		return nil, err
	}
	known, err := typesAt(ctx, dir, "HEAD")
	if err != nil {
		return nil, err
	}
	hist, _, err := sc.checkRevs(ctx, dir, known, "--branches", "HEAD")
	if err != nil {
		return nil, err
	}
	return append(out, hist...), nil
}
