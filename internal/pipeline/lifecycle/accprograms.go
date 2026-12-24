package lifecycle

import (
	"context"
	"fmt"
	"strings"

	"github.com/andrewrong/foreman/internal/spec/model"
)

// accProgram is one program a verify=command item starts.
type accProgram struct{ item, prog string }

// accPrograms are the programs the draft's executable acceptance items start
// (D-309), per item, in outcome order.
func accPrograms(d model.Draft) []accProgram {
	var out []accProgram
	for _, b := range d.Bodies() {
		for _, a := range b.Spec.Outcome {
			if a.Verify != model.VerifyCommand {
				continue
			}
			for _, p := range model.AcceptancePrograms(a.VerifyDetail) {
				out = append(out, accProgram{a.ID, p})
			}
		}
	}
	return out
}

func uniqueProgs(in []accProgram) []string {
	var out []string
	seen := map[string]bool{}
	for _, p := range in {
		if !seen[p.prog] {
			seen[p.prog] = true
			out = append(out, p.prog)
		}
	}
	return out
}

// ProgramSkipNote says the programs of the draft's command items were not
// resolved against the check environment (D-309), or "" when it has none. The
// reason is why the environment could not be asked.
func ProgramSkipNote(d model.Draft, reason string) string {
	progs := uniqueProgs(accPrograms(d))
	if len(progs) == 0 {
		return ""
	}
	return fmt.Sprintf("acceptance command programs (%s) were not resolved in the check environment (%s); a program missing there is found only when the check stage runs the item",
		strings.Join(progs, ", "), reason)
}

// programProblems resolves the programs of the draft's command items in the
// check environment of the draft's project (D-309). A program that does not
// resolve is a problem (E-ACC.cmd_missing): the item exits 127 in the check
// stage, whatever the code does. An environment that cannot be asked rejects
// nothing; the second result then says the check was skipped.
func (dr *Drafts) programProblems(ctx context.Context, d model.Draft) (problems []string, note string) {
	ps := accPrograms(d)
	if len(ps) == 0 {
		return nil, ""
	}
	project, ok := dr.d.Resolve(d.ReqID)
	if dr.d.ProgramProbe == nil || !ok {
		return nil, ProgramSkipNote(d, "no check environment is available here")
	}
	missing, err := dr.d.ProgramProbe(ctx, project, uniqueProgs(ps))
	if err != nil {
		return nil, ProgramSkipNote(d, firstLine(err.Error()))
	}
	gone := map[string]bool{}
	for _, m := range missing {
		gone[m] = true
	}
	for k, b := range d.Bodies() {
		prefix := ""
		if d.Parts != nil {
			prefix = fmt.Sprintf("部分 %d：", k+1)
		}
		for i, a := range b.Spec.Outcome {
			if a.Verify != model.VerifyCommand {
				continue
			}
			for _, p := range model.AcceptancePrograms(a.VerifyDetail) {
				if gone[p] {
					problems = append(problems, fmt.Sprintf("%soutcome[%d].verify_detail: E-ACC.cmd_missing: %s: the command starts %q, which cannot be resolved in the project's check environment (`command -v %s` fails), "+
						"so the item exits 127 whatever the code does; run it through the project's runner, for example `uv run %s ...` for a Python project, or use a program the check environment provides (D-309)",
						prefix, i, a.ID, p, p, p))
				}
			}
		}
	}
	return problems, ""
}

func firstLine(s string) string { return strings.SplitN(s, "\n", 2)[0] }
