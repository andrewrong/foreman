package sched

import "github.com/andrewrong/foreman/internal/pipeline/sched/rows"

type (
	stepRow = rows.Step
	reqRow  = rows.Req
	runRow  = rows.Run
)

func fixOutcome(i stepRow, all []stepRow) string { return rows.FixOutcome(i, all) }
func singleStep(all []stepRow) string            { return rows.SingleStep(all) }
