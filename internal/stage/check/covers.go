package check

import (
	"context"
	"fmt"
	"maps"
	"path"
	"slices"
	"sort"
	"strings"

	"github.com/andrewrong/foreman/internal/workspace/integrate"
)

// The covers markers (D-294, D-295): a test carrying "covers: A<n>" asserts
// acceptance item n. Read from the history base..head, they say which items the
// change brought no new test for, and fill the pull request's table.

// CoverItem is one acceptance item of the PR body table.
type CoverItem struct{ ID, Text string }

// testKey identifies a test: package directory plus name, whatever file it sits
// in (a rename or a move to another file is not new).
func testKey(file, name string) string { return path.Dir(file) + "\x00" + name }

// commitTests are the keys of the new tests a commit adds to its test files.
// The files are read in one batch (D-697).
func commitTests(ctx context.Context, integ *integrate.Dir, c integrate.Commit) ([]string, error) {
	var refs []integrate.FileRef
	for _, f := range c.Files {
		if !IsTestFile(f.Path) {
			continue
		}
		if !f.Added { // the old text of a modified or deleted file: its tests existed before
			refs = append(refs, integrate.FileRef{Rev: c.SHA + "^", Path: f.Path})
		}
		if !f.Deleted {
			refs = append(refs, integrate.FileRef{Rev: c.SHA, Path: f.Path})
		}
	}
	files, err := integ.FilesRead(ctx, refs)
	if err != nil {
		return nil, err
	}
	before := map[string]bool{}
	var now []string
	for i, r := range refs {
		old := r.Rev != c.SHA
		if !files[i].OK && !old {
			return nil, nil
		}
		for _, t := range scanTests(r.Path, files[i].Content) {
			if old {
				before[testKey(r.Path, t.Name)] = true
			} else {
				now = append(now, testKey(r.Path, t.Name))
			}
		}
	}
	return slices.DeleteFunc(now, func(k string) bool { return before[k] }), nil
}

// history is base..head read once: the commit that added each test first, and the
// covers markers the tests carry at the head.
type history struct {
	first  map[string]string   // test key -> short sha of the commit that added it first
	covers map[string][]string // test key -> items its marker names at the head
}

func loadHistory(ctx context.Context, integ *integrate.Dir, base, head string) (*history, error) {
	commits, err := integ.CommitsBetween(ctx, base, head)
	if err != nil {
		return nil, fmt.Errorf("covers: commits: %w", err)
	}
	h := &history{first: map[string]string{}, covers: map[string][]string{}}
	files := map[string]bool{}
	for _, c := range commits {
		tests, err := commitTests(ctx, integ, c)
		if err != nil {
			return nil, fmt.Errorf("covers: tests of %s: %w", short(c.SHA), err)
		}
		for _, k := range tests {
			if _, ok := h.first[k]; !ok {
				h.first[k] = short(c.SHA)
			}
		}
		for _, f := range c.Files {
			if IsTestFile(f.Path) {
				files[f.Path] = true
			}
		}
	}
	var refs []integrate.FileRef
	for _, f := range slices.Sorted(maps.Keys(files)) {
		refs = append(refs, integrate.FileRef{Rev: head, Path: f})
	}
	atHead, err := integ.FilesRead(ctx, refs)
	if err != nil {
		return nil, err
	}
	for i, r := range refs { // a file gone at the head has no content, so no markers
		for _, t := range scanTests(r.Path, atHead[i].Content) {
			if len(t.Covers) > 0 {
				k := testKey(r.Path, t.Name)
				h.covers[k] = append(h.covers[k], t.Covers...)
			}
		}
	}
	return h, nil
}

func nameOf(key string) string { return key[strings.Index(key, "\x00")+1:] }

// addedCovers maps each item to the covers tests (by the markers at the head) the
// history base..head added, and each such test name to the commit that added it first.
func addedCovers(ctx context.Context, integ *integrate.Dir, base, head string) (by map[string][]string, first map[string]string, err error) {
	v, err := integ.Remember(base, head, func() (any, error) { return loadHistory(ctx, integ, base, head) })
	if err != nil {
		return nil, nil, err
	}
	h := v.(*history) // read only from here on
	by, first = map[string][]string{}, map[string]string{}
	for k, c := range h.first {
		first[nameOf(k)] = c
		for _, id := range h.covers[k] {
			if !slices.Contains(by[id], nameOf(k)) {
				by[id] = append(by[id], nameOf(k))
			}
		}
	}
	return by, first, nil
}

// UncoveredItems are the acceptance items (of ids, in order) that no covers test
// added in base..head names (D-294): they rely on existing tests, CI or review.
func UncoveredItems(ctx context.Context, integ *integrate.Dir, base, head string, ids []string) ([]string, error) {
	by, _, err := addedCovers(ctx, integ, base, head)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, id := range ids {
		if len(by[id]) == 0 {
			out = append(out, id)
		}
	}
	return out, nil
}

func short(sha string) string {
	if len(sha) > 7 {
		return sha[:7]
	}
	return sha
}

// NoNewTest is the PR table cell of an item no covers test of the history names.
const NoNewTest = "无新测试：依赖既有测试/CI 或评审判断"

// CoverageTable is the PR body table "验收条目 → 测试 → 添加提交 → 最终绿" of the
// session history base..head.
func CoverageTable(ctx context.Context, integ *integrate.Dir, base, head string, items []CoverItem) (string, error) {
	covered, first, err := addedCovers(ctx, integ, base, head)
	if err != nil {
		return "", err
	}
	cell := func(s string) string { return strings.ReplaceAll(strings.ReplaceAll(s, "|", "\\|"), "\n", " ") }
	var b strings.Builder
	b.WriteString("| 验收条目 | 内容 | 测试 | 添加提交 | 最终绿 |\n| --- | --- | --- | --- | --- |\n")
	for _, it := range items {
		tests := append([]string(nil), covered[it.ID]...)
		sort.Strings(tests)
		var commits []string
		for _, t := range tests {
			commits = append(commits, first[t])
		}
		list, verdict := strings.Join(tests, ", "), "✅"
		if len(tests) == 0 {
			list, verdict = NoNewTest, "➖"
		}
		fmt.Fprintf(&b, "| %s | %s | %s | %s | %s |\n", it.ID, cell(it.Text), cell(list), strings.Join(commits, ", "), verdict)
	}
	return b.String(), nil
}
