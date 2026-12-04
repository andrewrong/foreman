package integrate

import (
	"context"
	"strings"
)

// Commit is one commit of a session branch with the files it touches.
type Commit struct {
	SHA, Subject string
	// Squash marks the commit the program made when it merged a step back (a Step-Id
	// trailer): the history it squashed was judged before.
	Squash bool
	Files  []FileChange
}

// FileChange is a file a commit adds, modifies or deletes.
type FileChange struct {
	Path    string
	Added   bool
	Deleted bool
}

// CommitsBetween lists the non-merge commits in base..head, oldest first, each
// with the files it changes against its parent (renames are an add and a delete).
func (d *Dir) CommitsBetween(ctx context.Context, base, head string) ([]Commit, error) {
	out, err := d.r.Run(ctx, d.Path, "rev-list", "--reverse", "--no-merges", base+".."+head)
	if err != nil {
		return nil, err
	}
	var commits []Commit
	for _, sha := range strings.Fields(out) {
		subject, err := d.r.Line(ctx, d.Path, "log", "-1", "--format=%s", sha)
		if err != nil {
			return nil, err
		}
		body, err := d.r.Run(ctx, d.Path, "log", "-1", "--format=%B", sha)
		if err != nil {
			return nil, err
		}
		raw, err := d.r.Run(ctx, d.Path, "diff-tree", "--root", "--no-commit-id", "--no-renames", "--name-status", "-r", "-z", sha)
		if err != nil {
			return nil, err
		}
		c := Commit{SHA: sha, Subject: subject, Squash: strings.Contains("\n"+body, "\nStep-Id: ")}
		parts := strings.Split(raw, "\x00")
		for i := 0; i+1 < len(parts); i += 2 {
			status, path := strings.TrimSpace(parts[i]), parts[i+1]
			if status == "" || path == "" {
				continue
			}
			c.Files = append(c.Files, FileChange{Path: path, Added: status[0] == 'A', Deleted: status[0] == 'D'})
		}
		commits = append(commits, c)
	}
	return commits, nil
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
