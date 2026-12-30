package integrate

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// FileRef names one file of one revision.
type FileRef struct{ Rev, Path string }

// File is the content of a FileRef; OK is false when the revision has no such file.
type File struct {
	Content string
	OK      bool
}

var errBatchFormat = errors.New("integrate: unexpected git cat-file output")

// FileAt is the content of path at rev; ok is false when rev has no such file.
// A rev that does not exist or a git that fails is an error.
func (d *Dir) FileAt(ctx context.Context, rev, path string) (content string, ok bool, err error) {
	f, err := d.FilesRead(ctx, []FileRef{{Rev: rev, Path: path}})
	if err != nil {
		return "", false, err
	}
	return f[0].Content, f[0].OK, nil
}

// FilesRead reads every ref, in order, with one git cat-file --batch that ends
// within the call (D-697). A ref the batch cannot find, or whose name does not
// fit on its input line, is looked up in the tree: only a tree without the
// entry makes it absent.
func (d *Dir) FilesRead(ctx context.Context, refs []FileRef) ([]File, error) {
	files := make([]File, len(refs))
	var in strings.Builder
	var batch, apart []int
	for i, r := range refs {
		if strings.ContainsAny(r.Rev+r.Path, "\r\n\x00") {
			apart = append(apart, i)
			continue
		}
		batch = append(batch, i)
		in.WriteString(r.Rev + ":" + r.Path + "\n")
	}
	if len(batch) > 0 {
		out, err := d.r.RunInput(ctx, d.Path, []byte(in.String()), "cat-file", "--batch")
		if err != nil {
			return nil, err
		}
		for _, i := range batch {
			var found bool
			files[i], found, out, err = parseBatch(out, refs[i].Rev+":"+refs[i].Path)
			if err != nil {
				return nil, fmt.Errorf("%w for %q", err, refs[i].Path)
			}
			if !found {
				apart = append(apart, i)
			}
		}
		if out != "" {
			return nil, errBatchFormat
		}
	}
	for _, i := range apart {
		f, err := d.fileInTree(ctx, refs[i])
		if err != nil {
			return nil, err
		}
		files[i] = f
	}
	return files, nil
}

// parseBatch takes the answer for name off the front of out. found is false
// when git could not resolve name; a tree or a gitlink is not a file.
func parseBatch(out, name string) (f File, found bool, rest string, err error) {
	if rest, ok := strings.CutPrefix(out, name+" missing\n"); ok {
		return File{}, false, rest, nil
	}
	head, rest, ok := strings.Cut(out, "\n")
	fields := strings.Fields(head)
	if ok && len(fields) == 2 && fields[1] == "submodule" && IsObjectID(fields[0]) {
		return File{}, true, rest, nil
	}
	if !ok || len(fields) != 3 || !IsObjectID(fields[0]) {
		return File{}, false, "", errBatchFormat
	}
	size, err := strconv.Atoi(fields[2])
	if err != nil || size < 0 || size >= len(rest) || rest[size] != '\n' {
		return File{}, false, "", errBatchFormat
	}
	if fields[1] == "blob" {
		f = File{Content: rest[:size], OK: true}
	}
	return f, true, rest[size+1:], nil
}

// fileInTree reads one file through its tree entry. A revision or tree git
// cannot read, or an entry whose blob it cannot read, is an error.
func (d *Dir) fileInTree(ctx context.Context, r FileRef) (File, error) {
	out, err := d.r.Run(ctx, d.Path, "ls-tree", "-z", "--full-tree", "--end-of-options", r.Rev, "--", r.Path)
	if err != nil {
		return File{}, err
	}
	for _, e := range strings.Split(out, "\x00") {
		meta, path, _ := strings.Cut(e, "\t")
		fields := strings.Fields(meta)
		if path != r.Path || len(fields) != 3 || fields[1] != "blob" {
			continue
		}
		body, err := d.r.Run(ctx, d.Path, "cat-file", "blob", fields[2])
		if err != nil {
			return File{}, err
		}
		return File{Content: body, OK: true}, nil
	}
	return File{}, nil
}
