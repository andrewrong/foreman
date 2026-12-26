package ops

import (
	"context"
	"errors"
	"fmt"
	"path"
	"strings"

	"github.com/google/go-github/v93/github"

	"github.com/andrewrong/foreman/internal/forge/client"
)

// IsRefusal is whether err is a 404, 409 or 422 answer: GitHub refused the call
// (the run is running again or is gone) and a retry would not help.
func IsRefusal(err error) bool {
	var un client.Unprocessable
	var cf client.Conflict
	var nf client.NotFound
	return errors.As(err, &un) || errors.As(err, &cf) || errors.As(err, &nf)
}

// WorkflowsDir is where GitHub reads workflows from.
const WorkflowsDir = ".github/workflows"

// maxWorkflowFiles bounds how many workflow files OP-15 reads: a repository
// with more is read up to the first ones, in name order.
const maxWorkflowFiles = 30

func opWorkflowsRead() spec {
	return spec{id: "OP-15"}
}

// WorkflowsRead is OP-15: the text of every .yml/.yaml file in
// .github/workflows at ref (the default branch), by file name. One listing
// call and one call per file; a repository without the directory answers an
// empty map, not an error. GitHub also answers 404 for a repository the token
// cannot read and for a missing ref, so the 404 means "no directory" only when
// the root lists at ref (D-633). Used by the onboarding check OB-7 (D-127 4).
func (o *Ops) WorkflowsRead(ctx context.Context, call Call, r Repo, ref string) (map[string]string, error) {
	opts := &github.RepositoryContentGetOptions{Ref: ref}
	var entries []*github.RepositoryContent
	err := o.do(ctx, call, opWorkflowsRead(), func(ctx context.Context, gh *github.Client) (*github.Response, error) {
		var resp *github.Response
		var err error
		_, entries, resp, err = gh.Repositories.GetContents(ctx, r.Owner, r.Name, WorkflowsDir, opts)
		return resp, err
	})
	var nf client.NotFound
	if errors.As(err, &nf) {
		err = o.do(ctx, call, opWorkflowsRead(), func(ctx context.Context, gh *github.Client) (*github.Response, error) {
			_, _, resp, err := gh.Repositories.GetContents(ctx, r.Owner, r.Name, "", opts)
			return resp, err
		})
		if err != nil {
			return nil, fmt.Errorf("repository not readable at %q: %w", ref, err)
		}
		return map[string]string{}, nil
	}
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	for _, e := range entries {
		name := e.GetName()
		ext := strings.ToLower(path.Ext(name))
		if e.GetType() != "file" || (ext != ".yml" && ext != ".yaml") {
			continue
		}
		if len(out) >= maxWorkflowFiles {
			break
		}
		var file *github.RepositoryContent
		err := o.do(ctx, call, opWorkflowsRead(), func(ctx context.Context, gh *github.Client) (*github.Response, error) {
			var resp *github.Response
			var err error
			file, _, resp, err = gh.Repositories.GetContents(ctx, r.Owner, r.Name, WorkflowsDir+"/"+name, opts)
			return resp, err
		})
		if err != nil {
			return nil, err
		}
		if file == nil {
			continue
		}
		text, err := file.GetContent()
		if err != nil {
			return nil, err
		}
		out[name] = text
	}
	return out, nil
}
