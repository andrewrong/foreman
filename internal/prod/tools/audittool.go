package tools

import (
	"context"
	"fmt"
	"strings"
)

// auditTool lists the project's audit rows, oldest first (PR-16). The broker
// masks the text like any other output.
func (b *Broker) auditTool(ctx context.Context, r Request) (outcome, error) {
	since, err := parseSince(r.Since, b.Clock.Now())
	if err != nil {
		return outcome{}, err
	}
	es, err := b.Audit.List(ctx, r.Project, since)
	if err != nil {
		return outcome{}, fmt.Errorf("reading the audit log failed")
	}
	lines := make([]string, 0, len(es))
	for _, e := range es {
		lines = append(lines, fmt.Sprintf("%s %s %s %s %s %s rows=%d trunc=%t redactions=%d %s %s",
			e.TS.UTC().Format("2006-01-02T15:04:05Z"), e.Caller, e.Tool, e.Target, e.Access, e.Result, e.Rows, e.Truncated, e.Redactions, e.Reason, e.ArgsDigest))
	}
	return outcome{text: strings.Join(lines, "\n"), access: "-", rows: len(lines), digest: "since=" + r.Since}, nil
}
