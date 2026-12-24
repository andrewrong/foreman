package draft

import (
	"fmt"
	"strings"

	"github.com/andrewrong/foreman/internal/spec/model"
	"github.com/andrewrong/foreman/internal/spec/validate"
)

// nodeInstallWarnings is one warning per command item that installs node
// dependencies (D-531, amends D-420): the checking stage links node_modules to a
// shared read-only tree (D-180, D-322), so the install fails there with
// ERR_PNPM_EPERM although draft check, which installs for real in a clean
// clone, passes it. foreman installs the dependencies itself (D-424).
func nodeInstallWarnings(raw []byte) []string {
	d, err := validate.DecodeDraft(raw)
	if err != nil {
		return nil
	}
	var out []string
	for k, b := range d.Bodies() {
		for _, o := range b.Spec.Outcome {
			if o.Verify != model.VerifyCommand {
				continue
			}
			if cmds := model.NodeInstallCommands(o.VerifyDetail); len(cmds) > 0 {
				part := ""
				if d.Parts != nil {
					part = fmt.Sprintf("部分 %d：", k+1)
				}
				out = append(out, fmt.Sprintf("%sacceptance %s runs `%s`: in the checking stage node_modules is a shared read-only tree, so an install there fails (ERR_PNPM_EPERM) although it passes here in a clean clone. foreman installs the dependencies itself; delete the install part from the command (keep other setup steps such as generating files)", part, o.ID, strings.Join(cmds, "`, `")))
			}
		}
	}
	return out
}
