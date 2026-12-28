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

func (c *recCleaner) SweepRefs(_ context.Context, reqID string, dropped bool, pr int) error {
	c.calls = append(c.calls, fmt.Sprintf("sweep:%s dropped=%t pr=%d", reqID, dropped, pr))
	return nil
}
