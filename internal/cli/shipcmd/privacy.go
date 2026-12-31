package shipcmd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/andrewrong/foreman/internal/app/stages"
	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/config/schema"
	"github.com/andrewrong/foreman/internal/ops/ship"
	"github.com/andrewrong/foreman/internal/secrets"
	stagecheck "github.com/andrewrong/foreman/internal/stage/check"
	"github.com/andrewrong/foreman/internal/workspace/leaks"
	"github.com/andrewrong/privguard"
)

// modelTokenSecret is the model token's file in the secrets directory.
const modelTokenSecret = "claude.token"

// noMarks closes a refusal. A ship asks nobody about a new allow mark (the
// proof holds no approvals), whatever the library's hints say about marks.
const noMarks = "\nA newly added gitleaks:allow or privguard:allow mark does not count in a ship, in a file or a message: do not mark a fake value, build the fake value at run time (assemble or generate it), and rewrite the commit that added it."

// ownGate is the privacy gate of the pipeline's push step over foreman's own
// repository (D-715): the same proof, the word lists of the live home, and no
// waiver of the second scanner.
func ownGate(clk clock.Clock, home, repo string, eff *schema.Effective, proj schema.Project, token string, out io.Writer) (func(ctx context.Context, dir, base, head string) error, error) {
	lists := schema.TermsPaths(home, shipService)
	own := []string{token}
	if m, err := secrets.Read(eff.Runtime.SecretsDir, modelTokenSecret, secrets.Token); err == nil {
		own = append(own, m.Reveal())
	}
	gate := privguard.PushGate{TermsPath: lists[0], ProjectTermsPath: lists[1], OwnSecrets: own,
		Approved: func() []privguard.ApprovedImage { return stages.ApprovedImages(proj) },
		Warn:     func(text string) { fmt.Fprintf(out, "[ship] privacy gate note: %s\n", text) }}
	// Who a commit that is not on the remote yet may be by: the repository's
	// configured identity and that of the sessions (D-708).
	git := ship.Git{Dir: repo, Operator: true} // set globally as often as in the repository (D-466)
	var identity []string
	for _, key := range []string{"user.name", "user.email"} {
		v, err := git.Run(context.Background(), "config", "--get", key)
		if err != nil {
			return nil, fmt.Errorf("the repository has no %s: %w", key, err)
		}
		identity = append(identity, strings.TrimSpace(v))
	}
	session := eff.Runtime.SessionGit
	proof := stagecheck.GateProof{Project: shipService, RequireTerms: proj.RequireTerms, Clock: clk, Leaks: leaks.Scanner{},
		Identities: []string{identity[0] + " <" + identity[1] + ">", session.Name + " <" + session.Email + ">"},
		Record: func(_ context.Context, r stagecheck.GateRun) {
			fmt.Fprintf(out, "[ship] privacy gate %s on %.7s (%d+%d words, %s)\n", r.Result, r.Commit, r.GlobalWords, r.ProjectWords, r.Duration.Round(100*time.Millisecond))
		}}
	return func(ctx context.Context, dir, base, head string) error {
		err := proof.Scan(ctx, gate, "", "ship", dir, base, head)
		var refused *privguard.Refusal
		if errors.As(err, &refused) {
			return errors.New(refused.Report("push") + noMarks)
		}
		return err
	}, nil
}
