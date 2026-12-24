package bpapply

import (
	"context"
	"errors"
	"fmt"
)

// recCleaner records the calls of the cleanup and fails the first failN calls
// of PRClose.
type recCleaner struct {
	calls []string
	failN int
}

func (c *recCleaner) RemoveSessionRepo(dir string) error {
	c.calls = append(c.calls, "repo:"+dir)
	return nil
}

func (c *recCleaner) PRClose(_ context.Context, reqID string, n int) error {
	c.calls = append(c.calls, fmt.Sprintf("close:%s#%d", reqID, n))
	if c.failN > 0 {
		c.failN--
		return errors.New("forge unavailable")
	}
	return nil
}

func (c *recCleaner) RefDelete(_ context.Context, reqID, branch string) error {
	c.calls = append(c.calls, "branch:"+reqID+":"+branch)
	return nil
}

// keepCleaner is a recCleaner that can also keep a branch (BranchKeeper); the
// first failKeep calls fail.
type keepCleaner struct {
	recCleaner
	failKeep int
}

func (c *keepCleaner) KeepBranch(_ context.Context, dir, branch, reqID string) error {
	c.calls = append(c.calls, "keep:"+reqID+":"+branch+"@"+dir)
	if c.failKeep > 0 {
		c.failKeep--
		return errors.New("keep repo unavailable")
	}
	return nil
}
