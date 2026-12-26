package privguard

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"os/exec"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
)

// KindTerm is the finding kind of a hit of the owner's terms list (global or
// project). It is the only kind that blocks onboarding (D-133).
const KindTerm = "owner-literal"

// topFiles is how many files a KindSummary names.
const topFiles = 3

// FileCount is the number of hits of one kind in one file.
type FileCount struct {
	File  string
	Count int
}

// KindSummary is the hits of one rule and kind over a tree: how many, and the
// files with the most. It never holds matched text.
type KindSummary struct {
	Rule, Kind string
	Count      int
	Top        []FileCount
}

// Baseline is the result of scanning every tracked file of a ref (OB-8): the
// project's privacy baseline. Lock files and other big generated files make
// many hits; they are reported, not blocked.
type Baseline struct {
	Ref     string // commit that was scanned
	Files   int    // files read and scanned
	Skipped int    // binary or over MaxFileBytes: not read line by line
	Kinds   []KindSummary
}

// TermHits is the number of hits of the terms list; any makes OB-8 fail.
func (b Baseline) TermHits() int {
	n := 0
	for _, k := range b.Kinds {
		if k.Kind == KindTerm {
			n += k.Count
		}
	}
	return n
}

// Total is the number of hits of every kind.
func (b Baseline) Total() int {
	n := 0
	for _, k := range b.Kinds {
		n += k.Count
	}
	return n
}

type blobRef struct{ sha, name string }

// tally counts hits by rule and kind, and per file within each.
type tally struct {
	mu sync.Mutex
	by map[[2]string]*kindTally
	// all keeps every finding with its line when set (ScanTreeHits).
	keep bool
	all  []Finding
}

type kindTally struct {
	count int
	files map[string]int
}

func (t *tally) add(name string, fs []Finding) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.keep {
		t.all = append(t.all, fs...)
	}
	for _, f := range fs {
		k := [2]string{f.Rule, f.Kind}
		kt := t.by[k]
		if kt == nil {
			kt = &kindTally{files: map[string]int{}}
			t.by[k] = kt
		}
		kt.count++
		kt.files[name]++
	}
}

// summary is the tally as KindSummary, most hits first, each with its top files.
func (t *tally) summary() []KindSummary {
	var out []KindSummary
	for k, kt := range t.by {
		ks := KindSummary{Rule: k[0], Kind: k[1], Count: kt.count}
		for f, n := range kt.files {
			ks.Top = append(ks.Top, FileCount{File: f, Count: n})
		}
		sort.Slice(ks.Top, func(i, j int) bool {
			if ks.Top[i].Count != ks.Top[j].Count {
				return ks.Top[i].Count > ks.Top[j].Count
			}
			return ks.Top[i].File < ks.Top[j].File
		})
		if len(ks.Top) > topFiles {
			ks.Top = ks.Top[:topFiles]
		}
		out = append(out, ks)
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.Count != b.Count {
			return a.Count > b.Count
		}
		return a.Rule+a.Kind < b.Rule+b.Kind
	})
	return out
}

// termScanner is a scanner of the terms alone (nil without terms).
func termScanner(terms []string) (*Scanner, error) {
	if len(terms) == 0 {
		return nil, nil
	}
	all, err := New(Config{Literals: terms})
	if err != nil {
		return nil, err
	}
	sc := &Scanner{gl: &glSet{generic: all.gl.generic}, reasons: map[string]bool{}, prints: map[string]bool{}}
	for _, r := range all.rules {
		if r.kind == KindTerm {
			sc.rules = append(sc.rules, r)
		}
	}
	return sc, nil
}

type scanJob struct {
	name string
	text []byte
}

// scanWorkers starts one worker per CPU that scans the jobs into t; wait
// returns once the channel is closed and drained.
func scanWorkers(base, termSc *Scanner, t *tally) (jobs chan scanJob, wait func()) {
	jobs = make(chan scanJob, 64)
	var wg sync.WaitGroup
	for i := 0; i < runtime.NumCPU(); i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := range jobs {
				text := string(j.text)
				fs := base.scanText(j.name, j.name, text)
				if termSc != nil {
					fs = append(fs, termSc.ScanText(j.name, text)...)
				}
				t.add(j.name, fs)
			}
		}()
	}
	return jobs, wg.Wait
}

// ScanTree scans the tracked files of ref in the git directory dir with the
// P1/P2 text rules plus terms (matched as whole words, any case). Terms are
// matched by their own scanner, so a term inside a longer match of another
// rule still counts as a term hit. Binary and oversized files are counted in
// Skipped. Every file is read through one git cat-file --batch process and
// scanned by one worker per CPU.
func ScanTree(ctx context.Context, dir, ref string, terms []string) (Baseline, error) {
	b, _, err := scanTree(ctx, dir, ref, terms, false)
	return b, err
}

// ScanTreeHits scans like ScanTree and returns every finding (file, line,
// rule, kind; never the matched text), sorted by file and line.
func ScanTreeHits(ctx context.Context, dir, ref string, terms []string) ([]Finding, error) {
	_, hits, err := scanTree(ctx, dir, ref, terms, true)
	return hits, err
}

func scanTree(ctx context.Context, dir, ref string, terms []string, keep bool) (Baseline, []Finding, error) {
	base, err := New(Config{})
	if err != nil {
		return Baseline{}, nil, err
	}
	termSc, err := termScanner(terms)
	if err != nil {
		return Baseline{}, nil, err
	}
	sha, err := gitOut(ctx, dir, "rev-parse", "--verify", "--end-of-options", ref+"^{commit}")
	if err != nil {
		return Baseline{}, nil, err
	}
	out := Baseline{Ref: strings.TrimSpace(string(sha))}
	blobs, err := listBlobs(ctx, dir, out.Ref)
	if err != nil {
		return Baseline{}, nil, err
	}
	t := &tally{by: map[[2]string]*kindTally{}, keep: keep}
	jobs, wait := scanWorkers(base, termSc, t)
	rerr := readBlobs(ctx, dir, blobs, func(b blobRef, content []byte, tooBig bool) {
		if tooBig || bytes.IndexByte(content[:min(len(content), 8000)], 0) >= 0 {
			out.Skipped++
			return
		}
		out.Files++
		jobs <- scanJob{name: b.name, text: content}
	})
	close(jobs)
	wait()
	if rerr != nil {
		return Baseline{}, nil, rerr
	}
	out.Kinds = t.summary()
	sort.Slice(t.all, func(i, j int) bool {
		a, b := t.all[i], t.all[j]
		if a.File != b.File {
			return a.File < b.File
		}
		if a.Line != b.Line {
			return a.Line < b.Line
		}
		return a.Kind < b.Kind
	})
	return out, t.all, nil
}

// listBlobs lists the regular blobs of commit (submodules are skipped).
func listBlobs(ctx context.Context, dir, commit string) ([]blobRef, error) {
	raw, err := gitOut(ctx, dir, "-c", "core.quotepath=off", "ls-tree", "-r", "-z", "--full-tree", commit)
	if err != nil {
		return nil, err
	}
	var out []blobRef
	for _, ent := range strings.Split(string(raw), "\x00") {
		meta, name, ok := strings.Cut(ent, "\t")
		if !ok {
			continue
		}
		f := strings.Fields(meta) // mode type sha
		if len(f) == 3 && f[1] == "blob" {
			out = append(out, blobRef{sha: f[2], name: name})
		}
	}
	return out, nil
}

// readBlobs streams the blobs through one git cat-file --batch. A blob over
// MaxFileBytes is skipped without being read into memory (tooBig, no content).
func readBlobs(ctx context.Context, dir string, blobs []blobRef, fn func(b blobRef, content []byte, tooBig bool)) error {
	cmd := exec.CommandContext(ctx, "git", "cat-file", "--batch")
	cmd.Dir = dir
	cmd.Env = ScrubbedGitEnv()
	in, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	outPipe, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("privguard: git cat-file: %w", err)
	}
	go func() {
		w := bufio.NewWriter(in)
		for _, b := range blobs {
			_, _ = w.WriteString(b.sha + "\n")
		}
		_ = w.Flush()
		_ = in.Close()
	}()
	r := bufio.NewReaderSize(outPipe, 1<<20)
	var rerr error
	for _, b := range blobs {
		header, err := r.ReadString('\n')
		if err != nil {
			rerr = err
			break
		}
		f := strings.Fields(header) // sha type size
		if len(f) != 3 {
			rerr = fmt.Errorf("privguard: git cat-file: unexpected answer for a tracked file")
			break
		}
		size, err := strconv.Atoi(f[2])
		if err != nil {
			rerr = err
			break
		}
		if size > MaxFileBytes {
			if _, err := io.CopyN(io.Discard, r, int64(size)+1); err != nil {
				rerr = err
				break
			}
			fn(b, nil, true)
			continue
		}
		buf := make([]byte, size+1) // the content and its trailing newline
		if _, err := io.ReadFull(r, buf); err != nil {
			rerr = err
			break
		}
		fn(b, buf[:size], false)
	}
	if rerr != nil {
		_ = cmd.Process.Kill()
	}
	werr := cmd.Wait()
	if rerr != nil {
		return fmt.Errorf("privguard: git cat-file: %w: %s", rerr, strings.TrimSpace(stderr.String()))
	}
	if werr != nil {
		return fmt.Errorf("privguard: git cat-file: %w: %s", werr, strings.TrimSpace(stderr.String()))
	}
	return nil
}
