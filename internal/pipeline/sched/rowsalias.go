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
	Prereq       = rows.Prereq
	Brief        = rows.Brief
	BugInfo      = rows.BugInfo
	InputSample  = rows.InputSample
	DesignFile   = rows.DesignFile
)

func singleStep(all []stepRow) string { return rows.SingleStep(all) }
