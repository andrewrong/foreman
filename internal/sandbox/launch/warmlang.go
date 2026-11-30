package launch

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// LangWarm is the warm-up of one language root besides Go (D-135): the commands
// of the language profile's warm list, run in the root with network access,
// filling the profile's caches. Like the Go steps they run outside the sandbox
// in foremand. NOTE: unlike the Go steps they are NOT free of project code:
// pnpm/uv installs may run lifecycle scripts and build backends of the project's
// dependencies (open conflict with the "no project code outside the sandbox"
// rule of WarmCache; reported to the owner, D-135).
type LangWarm struct {
	Lang string
	Dir  string // root, relative to Warm.Src ("." for the repository root)
	// Caches maps an environment variable to the name of its directory in the
	// project cache master (warm/<name>).
	Caches map[string]string
	// Commands are the argv lists, placeholders already expanded.
	Commands [][]string
}

// langCacheNames returns the distinct cache directory names of the roots.
func langCacheNames(langs []LangWarm) []string {
	seen := map[string]bool{}
	var out []string
	for _, l := range langs {
		for _, n := range l.Caches {
			if !seen[n] {
				seen[n] = true
				out = append(out, n)
			}
		}
	}
	return out
}

// runLangWarm runs the warm commands of every language root. A failure never
// fails the warm-up (the Go cache is still useful, and an unreadable language
// must not stop the others): it is returned per language for the report (OB-12).
func runLangWarm(ctx context.Context, w Warm, dirs map[string]string, env []string, log *bytes.Buffer) []string {
	var failed []string
	for _, l := range w.Langs {
		lenv := append([]string(nil), env...)
		for v, name := range l.Caches {
			lenv = append(lenv, v+"="+dirs[name])
		}
		if err := runLangCommands(ctx, w, l, lenv, log); err != nil {
			fmt.Fprintf(log, "(continuing: %s: %v)\n", l.Lang, err)
			failed = append(failed, fmt.Sprintf("%s %s: %v", l.Lang, l.Dir, err))
		}
	}
	return failed
}

func runLangCommands(ctx context.Context, w Warm, l LangWarm, env []string, log *bytes.Buffer) error {
	dir, err := workDir(w.Src, l.Dir)
	if err != nil {
		return err
	}
	for _, argv := range l.Commands {
		bin, err := lookPath(argv[0], w.Path)
		if err != nil {
			return err
		}
		fmt.Fprintf(log, "$ (%s) %s\n", l.Dir, strings.Join(argv, " "))
		cmd := exec.CommandContext(ctx, bin, argv[1:]...)
		cmd.Dir, cmd.Env, cmd.Stdout, cmd.Stderr = dir, env, log, log
		if err := cmd.Run(); err != nil {
			return fmt.Errorf("%s: %w", strings.Join(argv[:min(len(argv), 3)], " "), err)
		}
	}
	return nil
}

// stageLangDirs creates, in stage, the directory of every language cache,
// starting from the live cache when there is one (incremental, like the Go
// caches).
func stageLangDirs(w Warm, stage string, dirs map[string]string) error {
	for _, n := range langCacheNames(w.Langs) {
		dirs[n] = filepath.Join(stage, n)
		if WarmedCommit(w.Master) != "" && CloneTree(filepath.Join(w.Master, warmDirName, n), dirs[n]) == nil {
			continue
		}
		if err := os.Mkdir(dirs[n], 0o700); err != nil {
			return err
		}
	}
	return nil
}
