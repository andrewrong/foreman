package integrate

import (
	"context"
	"fmt"
	"github.com/andrewrong/privguard"
	"strconv"
	"strings"
)

// Packet is what the program reads from the repository for a reviewer
// (D-155, D-162): the stat and the diff with 3 lines of context. It is not
// complete when Truncated is set: Omitted then lists what the diff leaves out
// and the reviewer must read those files itself.
type Packet struct {
	Stat      string        // diff --stat of the change
	Diff      string        // the change with 3 lines of context, whole files only, at most maxBytes
	Truncated bool          // some changed files are not in Diff
	Omitted   []OmittedFile // the files left out of Diff, with their changed lines
	DiffBytes int           // size of the full diff, before any cut
	Range     string        // base...head as short shas: exactly what the diff was taken between
	Files     []string      // every changed path of the range, even those a cut diff leaves out
}

// OmittedFile is a changed file that did not fit into the packet's diff.
type OmittedFile struct {
	Path           string
	Added, Deleted int // changed lines; -1 for a binary file
}

const (
	statBytes = 4 << 10 // cap of the stat
)

// StepRange is the base and head a step's diff is read between. A step's first
// review (base empty) starts at the requirement branch, so it shows the step's
// own change and not the steps already merged into that branch (D-046 5,
// D-162); the default branch is the base while that branch does not exist yet.
// branch, when set, is the head instead (the integrate step reviews the pull
// request).
func (d *Dir) StepRange(ctx context.Context, stepID, branch, base string) (string, string) {
	if base == "" {
		base = "refs/remotes/mirror/" + d.Default
		if req, _, ok := strings.Cut(stepID, "/"); ok && branch == "" {
			ref := "refs/heads/foreman/" + req
			if _, err := d.r.Run(ctx, d.Path, "rev-parse", "--verify", "-q", ref); err == nil {
				base = ref
			}
		}
	}
	if branch != "" {
		return base, "refs/heads/" + branch
	}
	return base, StepRefPrefix + "steps/" + stepID
}

// ReviewPacket reads the change base...head from the integration directory.
// The diff has 3 lines of context. When it exceeds maxBytes, whole files are
// kept in path order while they fit and the others are listed in Omitted; a
// git call that fails leaves the matching part empty and the reviewer reads
// the repository itself.
func (d *Dir) ReviewPacket(ctx context.Context, base, head string, maxBytes int) Packet {
	var p Packet
	rng := base + "..." + head
	sha := func(ref string) string {
		if s, err := d.r.Line(ctx, d.Path, "rev-parse", "--short=12", ref); err == nil {
			return s
		}
		return ref
	}
	p.Range = sha(base) + "..." + sha(head)
	git := func(args ...string) (string, error) {
		return d.r.Run(ctx, d.Path, append([]string{"diff", "--no-color", "--no-renames"}, append(args, rng)...)...)
	}
	if out, err := git("--stat=100"); err == nil {
		p.Stat = clipTo(strings.TrimRight(out, "\n"), statBytes)
	}
	p.Stat += d.newAllowMarkers(ctx, base, head)
	if out, err := git("--name-only", "-z"); err == nil {
		p.Files = strings.Split(strings.TrimRight(out, "\x00"), "\x00")
	}
	full, err := git("-U3")
	if err != nil {
		return p
	}
	full = d.NameBinaries(ctx, full)
	p.DiffBytes = len(full)
	if len(full) <= maxBytes {
		p.Diff = full
		return p
	}
	nums, _ := git("--numstat")
	p.Diff, p.Omitted = cutFiles(full, numstat(nums), maxBytes)
	p.Truncated = true
	return p
}

// newAllowMarkers is what the stat says of the gitleaks:allow lines base..head
// adds (D-704): the secret scan skips them, and the diff may be cut.
func (d *Dir) newAllowMarkers(ctx context.Context, base, head string) string {
	texts, err := privguard.AddedTexts(ctx, d.Path, base, head)
	if err != nil {
		return "\nThe added gitleaks:allow lines could not be listed; look for them in the diff."
	}
	var at []string
	for _, t := range texts {
		for _, l := range t.Lines {
			if t.Path != "" && strings.Contains(l.Text, "gitleaks:allow") {
				at = append(at, fmt.Sprintf("%s:%d", t.Path, l.Number))
			}
		}
	}
	if len(at) == 0 {
		return ""
	}
	return clipTo("\nNew gitleaks:allow lines, which the secret scan skips (check each is justified): "+strings.Join(at, ", "), statBytes)
}

// NameBinaries follows each binary file of a diff, whose content is not shown,
// with its size and blob hash (D-701).
func (d *Dir) NameBinaries(ctx context.Context, diff string) string {
	var out strings.Builder
	for _, part := range splitFiles(diff) {
		out.WriteString(part)
		_, after, ok := strings.Cut(part, "\nindex ")
		if !ok || !strings.Contains(part, "\nBinary files ") {
			continue
		}
		ids, _, _ := strings.Cut(after, "\n")
		ids, _, _ = strings.Cut(ids, " ") // the mode
		before, blob, _ := strings.Cut(ids, "..")
		what := "binary file"
		if strings.Trim(blob, "0") == "" {
			blob, what = before, "deleted binary file, was"
		}
		if size, err := d.r.Line(ctx, d.Path, "cat-file", "-s", blob); err == nil {
			out.WriteString(what + ": " + size + " bytes, blob " + blob + "\n")
		}
	}
	return out.String()
}

// cutFiles keeps the per-file parts of a unified diff, in order, while they fit
// into maxBytes, and returns the parts that did not as OmittedFile entries.
func cutFiles(full string, lines map[string][2]int, maxBytes int) (string, []OmittedFile) {
	var kept strings.Builder
	var omitted []OmittedFile
	for _, part := range splitFiles(full) {
		if kept.Len()+len(part) <= maxBytes {
			kept.WriteString(part)
			continue
		}
		path := partPath(part)
		n, ok := lines[path]
		if !ok {
			n = [2]int{-1, -1}
		}
		omitted = append(omitted, OmittedFile{Path: path, Added: n[0], Deleted: n[1]})
	}
	return kept.String(), omitted
}

// splitFiles splits a unified diff into its per-file parts, each starting at
// its "diff --git" line.
func splitFiles(diff string) []string {
	var parts []string
	for len(diff) > 0 {
		i := strings.Index(diff[1:], "\ndiff --git ")
		if i < 0 {
			parts, diff = append(parts, diff), ""
			break
		}
		parts, diff = append(parts, diff[:i+2]), diff[i+2:]
	}
	return parts
}

// partPath is the new path named by the first line of a per-file part.
func partPath(part string) string {
	first, _, _ := strings.Cut(part, "\n")
	if _, b, ok := strings.Cut(first, " b/"); ok {
		return b
	}
	return strings.TrimPrefix(first, "diff --git ")
}

// numstat parses `git diff --numstat` into path -> {added, deleted}; a binary
// file is {-1, -1}.
func numstat(out string) map[string][2]int {
	m := map[string][2]int{}
	for _, l := range strings.Split(out, "\n") {
		f := strings.SplitN(l, "\t", 3)
		if len(f) != 3 {
			continue
		}
		a, errA := strconv.Atoi(f[0])
		del, errD := strconv.Atoi(f[1])
		if errA != nil || errD != nil {
			a, del = -1, -1
		}
		path := f[2]
		m[path] = [2]int{a, del}
	}
	return m
}

func clipTo(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "\n..."
}
