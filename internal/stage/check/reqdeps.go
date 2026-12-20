package check

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/andrewrong/foreman/internal/sandbox/launch"
	"github.com/andrewrong/foreman/internal/sandbox/policy"
	"github.com/andrewrong/foreman/internal/spec/model"
)

// requirementDeps downloads, once, the dependencies of a coder's requirement
// that upgrades tool versions (D-549): launch.WarmRequirement runs only a
// root's fetch command, in the sandbox, into the requirement's own cache; the
// L0 commands that follow stay offline in the unchanged sandbox and clone
// their private caches from it (pol gets the cache). stop says the check ends
// with the returned event: a failed download is the coder's when it proves a
// lockfile mismatch, the environment's otherwise.
func requirementDeps(ctx context.Context, env Env, r l0Job, pol *policy.Policy, log *bytes.Buffer) (ev model.Event, stop bool, err error) {
	master := env.Policy.ProjectCacheDir
	if r.ReqKey == "" || len(r.Profiles) == 0 || master == "" {
		return model.Event{}, false, nil
	}
	src := pol.SessionRepo()
	langs := LangWarms(r.Profiles, src)
	fetches := false
	for _, l := range langs {
		fetches = fetches || len(l.Fetch) > 0
	}
	if !fetches {
		return model.Event{}, false, nil
	}
	in := env.Policy
	if env.Toolchain != nil {
		tc, err := env.Toolchain.Toolchain(ctx, src)
		if err != nil {
			return model.Event{}, true, err
		}
		in = in.WithToolchain(tc.Path, tc.Read).WithToolchainEnv(tc.Env)
	}
	res, err := launch.WarmRequirement(ctx, launch.ReqWarm{Master: master, Key: r.ReqKey, Src: src, Langs: langs,
		Sandbox: &launch.LangSandbox{Launcher: env.Launcher, Inputs: in}})
	if res.Log != "" {
		fmt.Fprintf(log, "# download of the requirement's own dependencies (D-549)\n%s", res.Log)
	}
	switch {
	case errors.Is(err, launch.ErrReqWarm):
		msg := env.redact(err.Error())
		if r.Coder && model.LockfileMismatch(msg) != "" {
			return lockfileEvent(env, r.Head, msg), true, nil
		}
		first, _, _ := strings.Cut(msg, "\n")
		return model.Event{Name: model.EventInfra, Head: r.Head, LogTail: logTail(msg),
			Detail: "download of the requirement's own dependencies failed: " + first}, true, nil
	case err != nil:
		return model.Event{}, true, err
	}
	if res.Dir != "" {
		*pol = pol.WithReqCache(res.Dir)
	}
	return model.Event{}, false, nil
}
