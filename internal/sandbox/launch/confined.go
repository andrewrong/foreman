package launch

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"

	"github.com/andrewrong/foreman/internal/sandbox/policy"
)

// Confined starts c.Program inside c's sandbox; without srt nothing starts.
func (l Launcher) Confined(ctx context.Context, c policy.Confined, args []string, io IO) (Process, error) {
	if l.SrtPath == "" || l.NodeDir == "" {
		return nil, errors.New("launch: a confined program needs sandbox.srt_path and sandbox.node_dir (D-711)")
	}
	c, err := c.Resolve()
	if err != nil {
		return nil, err
	}
	settings, err := c.SettingsJSON()
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(c.Tmp(), 0o700); err != nil {
		return nil, err
	}
	if err := writePrivate(c.SettingsPath(), settings); err != nil {
		return nil, err
	}
	var node []string
	if runtime.GOOS == "darwin" {
		ports, err := l.livePorts(ctx)
		if err != nil {
			return nil, err
		}
		if node, err = policy.ProfileImport(c.ProfileDenies(ports)); err != nil {
			return nil, err
		}
	}
	r := l.Runner
	if r == nil {
		r = ExecRunner{Grace: l.KillGrace, Clock: l.Clock}
	}
	return r.Start(ctx, Spec{Path: filepath.Join(l.NodeDir, "node"), Args: append(append(node, l.SrtPath), Command(c.SettingsPath(), append([]string{c.Program}, args...))...),
		Env: c.Env(), Dir: c.Tmp(), Stdin: io.Stdin, Stdout: io.Stdout, Stderr: io.Stderr})
}
