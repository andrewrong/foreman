package sched

import "github.com/andrewrong/foreman/internal/pipeline/sched/rows"

type (
	stepRow      = rows.Step
	reqRow       = rows.Req
	runRow       = rows.Run
	DiffSpec     = rows.DiffSpec
	ReviewPacket = rows.ReviewPacket
	OmittedFile  = rows.OmittedFile
	Acc          = rows.Acc
	StepAcc      = rows.StepAcc
	StepLine     = rows.StepLine
	Failure      = rows.Failure
	FindingLine  = rows.FindingLine
	Attempt      = rows.Attempt
	Brief        = rows.Brief
)

func fixOutcome(i stepRow, all []stepRow) string { return rows.FixOutcome(i, all) }
func singleStep(all []stepRow) string            { return rows.SingleStep(all) }
