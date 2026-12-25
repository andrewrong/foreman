package configcmd

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/andrewrong/foreman/internal/cli/keepercmd"
	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/keeper/configedit"
)

const renameCrewUsage = "usage: foreman config rename-crew [--apply]"

// crewRenamable are the legacy names the migration maps to KEEPER_* (D-617);
// whole tokens only, so CREW_SERVICES_X or XCREW_IMAGE stay as they are.
var crewRenamable = regexp.MustCompile(`\bCREW_(SECRETS|SERVICE_DIR|SERVICE|IMAGE)\b`)

// renameFile is one file the rename rewrites: its path relative to
// config/, the original and the rewritten text, and the per-token changes.
type renameFile struct {
	rel      string
	old, new string
	mode     os.FileMode
	changes  []string
}

// runRenameCrew is `foreman config rename-crew [--apply]` (D-617): the one-shot
// move of the live services.toml and config/env/*.env from the CREW_* names to
// KEEPER_*. A dry run prints file:line old -> new; --apply validates the
// rewritten services.toml with the loader of `config check`, backs the
// originals up under keeper/configedits/backups, writes each file atomically
// with its mode and audits the change.
func runRenameCrew(args []string, stdout, stderr io.Writer) int {
	apply := len(args) == 1 && args[0] == "--apply"
	if len(args) > 1 || (len(args) == 1 && !apply) {
		fmt.Fprintln(stderr, renameCrewUsage)
		return 2
	}
	home := os.Getenv("FOREMAN_HOME")
	if home == "" {
		fmt.Fprintln(stderr, "foreman config rename-crew: FOREMAN_HOME is not set")
		return 1
	}
	files, err := planRenameCrew(home)
	if err != nil {
		fmt.Fprintln(stderr, "foreman config rename-crew:", err)
		return 1
	}
	if len(files) == 0 {
		fmt.Fprintln(stdout, "没有需要改名的 CREW_* 引用")
		return 0
	}
	for _, f := range files {
		for _, c := range f.changes {
			fmt.Fprintln(stdout, c)
		}
	}
	if !apply {
		fmt.Fprintln(stdout, "以上是预演，没有改动任何文件；确认后加 --apply 执行")
		return 0
	}
	if err := applyRenameCrew(home, files); err != nil {
		fmt.Fprintln(stderr, "foreman config rename-crew:", err)
		return 1
	}
	fmt.Fprintf(stdout, "已改写 %d 个文件，原文件已备份到 keeper/configedits/backups/\n", len(files))
	fmt.Fprintln(stdout, "生效：keeper 每轮都重读 services.toml 与 env 文件，辅助命令（migrate、busy_check）下次运行即用新名；已在运行的服务进程保留旧环境，需要 foreman restart <服务> 才拿到新的环境变量（env 文件里改名的服务：optdesk-serve、optdesk-scheduler、typeless-rs 等）")
	return 0
}

// planRenameCrew reads services.toml and config/env/*.env of home and returns
// the files that change, in a stable order. Comment-only lines are left alone.
func planRenameCrew(home string) ([]renameFile, error) {
	paths := []string{filepath.Join(home, "config", "services.toml")}
	envs, _ := filepath.Glob(filepath.Join(home, "config", "env", "*.env"))
	sort.Strings(envs)
	var out []renameFile
	for _, p := range append(paths, envs...) {
		st, err := os.Stat(p)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return nil, err
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return nil, err
		}
		rel, _ := filepath.Rel(filepath.Join(home, "config"), p)
		f := renameFile{rel: rel, old: string(b), mode: st.Mode().Perm()}
		lines := strings.SplitAfter(f.old, "\n")
		for i, l := range lines {
			if strings.HasPrefix(strings.TrimSpace(l), "#") {
				continue
			}
			for _, m := range crewRenamable.FindAllString(l, -1) {
				f.changes = append(f.changes, fmt.Sprintf("%s:%d: %s -> KEEPER_%s", rel, i+1, m, strings.TrimPrefix(m, "CREW_")))
			}
			lines[i] = crewRenamable.ReplaceAllStringFunc(l, func(m string) string { return "KEEPER_" + strings.TrimPrefix(m, "CREW_") })
		}
		f.new = strings.Join(lines, "")
		if f.new != f.old {
			out = append(out, f)
		}
	}
	return out, nil
}

func applyRenameCrew(home string, files []renameFile) error {
	for _, f := range files {
		if f.rel == "services.toml" {
			if _, _, err := keepercmd.LoadWithServices(home, nil, []byte(f.new)); err != nil {
				return fmt.Errorf("改名后的 services.toml 无法加载，没有写入任何文件：%w", err)
			}
		}
	}
	now := clock.Real().Now().UTC()
	id := "rename-crew-" + now.Format("20060102T150405Z")
	bdir := filepath.Join(home, "keeper", "configedits", "backups", id)
	for _, f := range files {
		if err := writeFileAtomic(filepath.Join(bdir, f.rel), []byte(f.old), 0o600); err != nil {
			return fmt.Errorf("备份失败，没有写入任何文件：%w", err)
		}
	}
	for _, f := range files {
		if err := writeFileAtomic(filepath.Join(home, "config", f.rel), []byte(f.new), f.mode); err != nil {
			return fmt.Errorf("写入 %s 失败（原文件在 %s）：%w", f.rel, bdir, err)
		}
	}
	names := make([]string, len(files))
	for i, f := range files {
		names[i] = f.rel
	}
	raw, _ := json.Marshal(configedit.Audit{Time: now, ID: id, Step: "written", Key: "rename-crew", Proposer: "owner-cli",
		Approver: "owner", Detail: strings.Join(names, ",")})
	af, err := os.OpenFile(filepath.Join(home, "keeper", "config-edits.jsonl"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return fmt.Errorf("审计记录写入失败（文件已改写）：%w", err)
	}
	defer af.Close()
	_, err = af.Write(append(raw, '\n'))
	return err
}

// writeFileAtomic replaces p through a temporary file in its directory, with
// permission mode.
func writeFileAtomic(p string, b []byte, mode os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(p), ".tmp-*")
	if err != nil {
		return err
	}
	_, werr := f.Write(b)
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	if werr == nil {
		werr = os.Chmod(f.Name(), mode)
	}
	if werr != nil {
		os.Remove(f.Name())
		return werr
	}
	return os.Rename(f.Name(), p)
}
