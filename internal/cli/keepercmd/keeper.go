package keepercmd

import (
	"context"
	"errors"
	"fmt"
	"github.com/andrewrong/foreman/internal/api/client"
	"github.com/andrewrong/foreman/internal/api/server"
	"github.com/andrewrong/foreman/internal/app/logging"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/config/schema"
	"github.com/andrewrong/foreman/internal/keeper/checks"
	"github.com/andrewrong/foreman/internal/keeper/configedit"
	"github.com/andrewrong/foreman/internal/keeper/deploy"
	"github.com/andrewrong/foreman/internal/keeper/deploy/webbuild"
	"github.com/andrewrong/foreman/internal/keeper/dockerway"
	"github.com/andrewrong/foreman/internal/keeper/ownerask"
	"github.com/andrewrong/foreman/internal/keeper/peek"
	"github.com/andrewrong/foreman/internal/keeper/services"
	"github.com/andrewrong/foreman/internal/keeper/supervise"
	"github.com/andrewrong/foreman/internal/keeper/tailnet"
)

// Services is services.toml plus the built-in foreman service (when
// a project named foreman exists), refused unless every repo is a project.
func Services(home string) (map[string]*services.Service, error) {
	all, _, err := Load(home)
	return all, err
}

// Load is Services plus the effective config.
func Load(home string) (map[string]*services.Service, *schema.Effective, error) {
	return LoadWith(home, nil)
}

// LoadWith is Load judging candidate project files (see
// schema.LoadWith) in place of or next to the ones on disk.
func LoadWith(home string, candidates map[string][]byte) (map[string]*services.Service, *schema.Effective, error) {
	return LoadWithServices(home, candidates, nil)
}

// LoadWithServices also judges servicesText, when given, in place of
// the services file on disk (D-377).
func LoadWithServices(home string, candidates map[string][]byte, servicesText []byte) (map[string]*services.Service, *schema.Effective, error) {
	eff, err := schema.LoadWith(home, candidates)
	if err != nil {
		return nil, nil, err
	}
	builtins := map[string]*services.Service{}
	if p, ok := eff.Projects["foreman"]; ok {
		builtins[deploy.SelfName] = deploy.Self(home, p.GitHubRepo, eff.Runtime.API.Listen)
		builtins[webbuild.Name] = webbuild.Service(home, p.GitHubRepo, eff.Runtime.Web.Listen)
	}
	if servicesText == nil {
		raw, err := os.ReadFile(filepath.Join(home, "config", "services.toml"))
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, nil, err
		}
		servicesText = raw
	}
	// A services.toml entry of the same name replaces a built-in service; one
	// holding only a tailnet table adjusts it (D-511).
	all, err := services.ParseOver(home, string(servicesText), os.ReadFile, builtins)
	if err != nil {
		return nil, nil, err
	}
	var served []string
	for _, p := range eff.Projects {
		served = append(served, p.GitHubRepo)
	}
	if err := services.CheckRepos(all, served); err != nil {
		return nil, nil, err
	}
	return all, eff, nil
}

// Status is the keeper section of `foreman status`; "" without services.
func Status(home string, clk clock.Clock) string {
	all, err := Services(home)
	if err != nil {
		return "\nkeeper：" + err.Error() + "\n"
	}
	return deploy.StatusText(home, all, stallNote(home, clk.Now()))
}

// stallNote says that a running keeper has not finished a round for too long
// (D-628), "" when it has or nothing shows otherwise.
func stallNote(home string, now time.Time) string {
	r, ok := supervise.ReadRound(home)
	if !ok || !now.After(r.Due) || peek.KeeperState(home) == peek.KeeperNotRunning {
		return ""
	}
	last := "启动后还没有完成过一轮检查"
	if !r.At.IsZero() {
		last = "最后一轮完成于 " + r.At.Local().Format("01-02 15:04")
	}
	return "keeper 检查停滞，" + last + "；下列运行状态是之前的记录，不代表现在"
}

// RequestDeploy is `foreman deploy <service> [commit] [--takeover]`: the
// owner's deploy. takeover lets a docker service replace containers of its
// compose project that another deployment created (D-345).
func RequestDeploy(home, service, sha string, takeover bool) error {
	all, err := Services(home)
	if err != nil {
		return err
	}
	if all[service] == nil {
		return fmt.Errorf("no service %q declared in config/services.toml", service)
	}
	if all[service].External() {
		return fmt.Errorf("%s: %s", service, deploy.ExternalDeployMsg)
	}
	return deploy.Enqueue(home, deploy.Request{Service: service, SHA: sha, Manual: true, Takeover: takeover})
}

// RequestDeploys is one manual deploy request for several services, so a build
// they share runs once (D-498; used by `foreman ship`).
func RequestDeploys(home string, names []string) error {
	all, err := Services(home)
	if err != nil {
		return err
	}
	for _, name := range names {
		if all[name] == nil {
			return fmt.Errorf("no service %q declared in config/services.toml", name)
		}
		if all[name].External() {
			return fmt.Errorf("%s: %s", name, deploy.ExternalDeployMsg)
		}
	}
	return deploy.Enqueue(home, deploy.Request{Services: names, Manual: true})
}

// RequestRestart is `foreman restart [service]`: queues a restart of the
// service on its current version for the keeper (D-161).
func RequestRestart(home, service string) error {
	all, err := Services(home)
	if err != nil {
		return err
	}
	if all[service] == nil {
		return fmt.Errorf("no service %q declared in config/services.toml", service)
	}
	return deploy.Enqueue(home, deploy.Request{Service: service, Manual: true, Restart: true})
}

// RequestStop and RequestStart are `foreman stop|start <service>` (D-208):
// the keeper writes or removes the owner's stop marker and stops or starts
// the process. foremand itself cannot be stopped.
func RequestStop(home, service string) error {
	if service == deploy.SelfName {
		return fmt.Errorf("不能停止 %s：keeper 的职责就是让它一直运行；要重启请用 foreman restart", service)
	}
	return requestLifecycle(home, deploy.Request{Service: service, Manual: true, Stop: true})
}

func RequestStart(home, service string) error {
	return requestLifecycle(home, deploy.Request{Service: service, Manual: true, Start: true})
}

func requestLifecycle(home string, r deploy.Request) error {
	all, err := Services(home)
	if err != nil {
		return err
	}
	if all[r.Service] == nil {
		return fmt.Errorf("no service %q declared in config/services.toml", r.Service)
	}
	return deploy.Enqueue(home, r)
}

// Run is `foreman keeper`: one keeper per home (run/keeper.lock) that
// supervises foremand and the declared services until ctx is done. Children
// keep running when it exits and are adopted by the next keeper.
func Run(ctx context.Context, home string, stdout, stderr io.Writer) int {
	if home == "" {
		fmt.Fprintln(stderr, "foreman keeper: FOREMAN_HOME is not set")
		return 1
	}
	if err := os.MkdirAll(filepath.Join(home, "run"), 0o700); err != nil {
		fmt.Fprintln(stderr, "foreman keeper:", err)
		return 1
	}
	all, eff, err := Load(home)
	if err == nil && len(all) == 0 {
		err = errors.New("no services: config/services.toml declares none and there is no foreman project")
	}
	if err != nil {
		fmt.Fprintln(stderr, "foreman keeper:", err)
		return 1
	}
	lock, err := os.OpenFile(filepath.Join(home, "run", "keeper.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err == nil {
		err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
	}
	if err != nil {
		fmt.Fprintln(stderr, "foreman keeper: another keeper holds run/keeper.lock or it cannot be opened:", err)
		return 1
	}
	defer lock.Close()
	logging.RaiseFileLimit(slog.New(slog.NewTextHandler(stdout, nil)))
	k, err := NewKeeper(home, clock.Real(), stdout, all, eff)
	if err == nil {
		err = k.Run(ctx)
	}
	if err != nil {
		fmt.Fprintln(stderr, "foreman keeper:", err)
		return 1
	}
	return 0
}

// NewKeeper wires the keeper with its deployer, supervisor and the docker way
// (D-345) for the declared services.
func NewKeeper(home string, clk clock.Clock, stdout io.Writer, all map[string]*services.Service, eff *schema.Effective) (*deploy.Keeper, error) {
	owner := socketOwner{socket: server.SocketPath(home)}
	out := &ownerask.Outbox{Home: home, Out: stdout, Clock: clk, Owner: owner}
	sup := &supervise.Supervisor{Clock: clk, SecretsDir: eff.Runtime.SecretsDir, Notify: out.Send}
	way := &dockerway.Way{Runner: dockerway.ExecRunner{}, Clock: clk, SecretsDir: eff.Runtime.SecretsDir}
	dep := &deploy.Deployer{Home: home, Clock: clk, Sup: sup, Notify: out.Send, Docker: way}
	dep.Gate = dep.OwnerGate(owner)
	dep.Live = owner.Live
	// D-332: the source is fetched by the foreman binary running now (the
	// installed one), so a broken new build cannot break its own deploy.
	bin, err := os.Executable()
	if err != nil {
		return nil, err
	}
	dep.Fetch = deploy.SourceFetchBin(home, bin)
	if self := all[deploy.SelfName]; self != nil {
		deploy.SelfHooks(dep, self)
		dep.PreBuild = (&webbuild.Builder{Repo: self.Repo, Clock: clk}).PreBuild // builds web/ (D-490)
	}
	k := &deploy.Keeper{Home: home, Clock: clk, Dep: dep, Sup: sup, Owner: owner, Out: out, Notify: out.Send, Log: out.Log,
		Services: func() (map[string]*services.Service, error) {
			m, err := Services(home)
			if err == nil && m[deploy.SelfName] != nil && all[deploy.SelfName] != nil {
				m[deploy.SelfName] = all[deploy.SelfName] // keep the one with hooks
			}
			return m, err
		}}
	watch := (&dockerway.Watcher{Way: way, Clock: clk, Owner: owner, Notify: out.Send}).Poll              // D-472, D-479
	upgrades := &configedit.Upgrades{Home: home, Clock: clk, Owner: owner, Images: way, Notify: out.Send, // D-476
		Restart: func(ctx context.Context, s *services.Service) { dep.Restart(ctx, s) }}
	chk := &checks.Checker{Clock: clk, Home: home, Notify: out.Send, Docker: way} // D-480
	tn := &tailnet.Reconciler{Clock: clk, Run: tailnet.ExecRunner{},              // D-511: failures go to the main window's mailbox, never to the owner
		Note: func(text string) {
			_, _ = client.NoteAdd(context.Background(), server.SocketPath(home), "keeper", text, "")
		},
		Log: func(text string) { fmt.Fprintln(os.Stderr, text) }}
	prune := &dockerway.Pruner{Runner: dockerway.ExecRunner{}, Clock: clk, Home: home, Notify: out.Send, // D-602: dry run unless the owner turned it on
		Config: dockerway.PruneConfig{Apply: eff.Runtime.Docker.Apply, Interval: eff.Runtime.Docker.Interval.D()},
		Logf:   func(format string, a ...any) { fmt.Fprintf(os.Stderr, format+"\n", a...) }}
	k.DockerWatch = func(ctx context.Context, all []*services.Service) {
		watch(ctx, all)
		prune.Poll(ctx, all)
		upgrades.Poll(ctx, all)
		chk.Poll(ctx, all)
		tn.Poll(ctx, all)
	}
	k.DeployFailed = owner.DeployFailed                     // D-415
	checkServices := configedit.CheckServicesBin(home, bin) // D-377
	k.CheckServices = func(ctx context.Context, candidate []byte) error { return allowHeld(checkServices(ctx, candidate)) }
	if self := all[deploy.SelfName]; self != nil {
		k.SelfBin = filepath.Join(self.Dir, "current", "bin", "foreman")
		check := deploy.ConfigCheckBin(home) // D-307
		k.ConfigCheck = func(ctx context.Context, bin string) error { return allowHeld(check(ctx, bin)) }
	}
	return k, nil
}

// allowHeld accepts a `config check` that only found a held project: the config
// loads, and one project's fault blocks no release or edit (D-692).
func allowHeld(err error) error {
	var ee *exec.ExitError
	if errors.As(err, &ee) && ee.ExitCode() == schema.ExitProjectHeld {
		return nil
	}
	return err
}
