package integrate

import (
	"context"
	"errors"
	"strings"
)

// Commit is one commit of a session branch with the files it touches.
type Commit struct {
	SHA, Subject string
	Files        []FileChange
}

// FileChange is a file a commit adds, modifies or deletes.
type FileChange struct {
	Path    string
	Added   bool
	Deleted bool
}

// CommitsBetween lists the non-merge commits in base..head, oldest first, each
// with the files it changes against its parent (renames are an add and a delete).
// One git log reads the whole range (D-697); output that is not exactly its
// format is an error, never a shorter list.
func (d *Dir) CommitsBetween(ctx context.Context, base, head string) ([]Commit, error) {
	out, err := d.r.Run(ctx, d.Path, "log", "--reverse", "--no-merges", "--root", "--no-renames",
		"--name-status", "-r", "-z", "--no-show-signature", "--no-ext-diff", "--no-textconv",
		"--format=%x00%H%x00%s", "--end-of-options", base+".."+head, "--")
	if err != nil {
		return nil, err
	}
	return parseLog(out)
}

// parseLog reads NUL-separated records: an empty field, the sha, the subject and
// then status and path pairs. A status is never empty, so the empty field starts
// the next commit; a path is taken by position, whatever it holds.
func parseLog(out string) ([]Commit, error) {
	if out == "" {
		return nil, nil
	}
	f := strings.Split(out, "\x00")
	if f[len(f)-1] != "" {
		return nil, errLogFormat
	}
	f = f[:len(f)-1]
	var commits []Commit
	for i := 0; i < len(f); {
		if f[i] != "" || i+2 >= len(f) || !isObjectID(f[i+1]) {
			return nil, errLogFormat
		}
		c := Commit{SHA: f[i+1], Subject: strings.TrimSpace(f[i+2])}
		for i += 3; i < len(f) && f[i] != ""; i += 2 {
			status := strings.TrimPrefix(f[i], "\n")
			if len(status) != 1 || status[0] < 'A' || status[0] > 'Z' || i+1 >= len(f) || f[i+1] == "" {
				return nil, errLogFormat
			}
			c.Files = append(c.Files, FileChange{Path: f[i+1], Added: status == "A", Deleted: status == "D"})
		}
		commits = append(commits, c)
	}
	return commits, nil
}

var errLogFormat = errors.New("integrate: unexpected git log output")

// isObjectID reports whether s is a full object id (SHA-1 or SHA-256).
func isObjectID(s string) bool {
	return (len(s) == 40 || len(s) == 64) && strings.Trim(s, "0123456789abcdef") == ""
}

// FileAt is the content of path at rev; ok is false when rev has no such file.
func (d *Dir) FileAt(ctx context.Context, rev, path string) (content string, ok bool, err error) {
	if _, err := d.r.Run(ctx, d.Path, "cat-file", "-e", rev+":"+path); err != nil {
		return "", false, nil
	}
	out, err := d.r.Run(ctx, d.Path, "show", rev+":"+path)
	if err != nil {
		return "", false, err
	}
	return out, true, nil
}

// FilesAt lists every file of the tree at rev.
func (d *Dir) FilesAt(ctx context.Context, rev string) ([]string, error) {
	out, err := d.r.Run(ctx, d.Path, "ls-tree", "-r", "--name-only", "-z", rev)
	if err != nil {
		return nil, err
	}
	var files []string
	for _, f := range strings.Split(out, "\x00") {
		if f != "" {
			files = append(files, f)
		}
	}
	return files, nil
}
