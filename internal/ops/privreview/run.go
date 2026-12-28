package privreview

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"

	"github.com/BurntSushi/toml"

	"github.com/andrewrong/foreman/internal/config/schema"
)

// The lines "privguard review" prints. Only the place, the category and the
// dismiss id of a finding are taken; the rest of the line is dropped.
var (
	findingLine = regexp.MustCompile(`^(.*:\d+): (person|account|amount|contact|address|internal|credential|other): .*\[([0-9a-f]+)\]$`)
	goneLine    = regexp.MustCompile(`^(.*:\d+): no longer at HEAD; the history still holds it \[([0-9a-f]+)\]$`)
	blocksLeft  = regexp.MustCompile(`^privguard review: not finished: \d+ block`)
	// A part the model never answered about; it is printed by every run until
	// it is dismissed.
	skippedLine = regexp.MustCompile(`^privguard review: not reviewed: (.*:\d+-\d+): .*review dismiss ([0-9a-f]+)$`)
	unreadLine  = regexp.MustCompile(`^privguard review: not finished: (.*) is too (?:large to read|long for one call); look at it yourself$`)
)

type repo struct {
	Name       string `toml:"name"`
	Path       string `toml:"path"`
	Visibility string `toml:"visibility"`
	Review     *bool  `toml:"review"`
}

type runner struct {
	cfg  schema.PrivacyReview
	home string // FOREMAN_HOME, for the model command
}

// repos are the public repositories of privguard's own registry that the owner
// did not switch off. A private one is never reviewed from here, even when
// privguard would allow it.
func (r runner) repos() ([]repo, error) {
	var c struct {
		Repos []repo `toml:"repo"`
	}
	if _, err := toml.DecodeFile(filepath.Join(r.cfg.Home, "config.toml"), &c); err != nil {
		// The error's own text carries the path or a line of the config.
		if pe := (toml.ParseError{}); errors.As(err, &pe) {
			return nil, fmt.Errorf("privguard 的登记第 %d 行有误", pe.Position.Line)
		}
		return nil, errors.New("读不了 privguard 的登记")
	}
	var out []repo
	for _, p := range c.Repos {
		if p.Visibility == "public" && (p.Review == nil || *p.Review) {
			out = append(out, p)
		}
	}
	if len(out) == 0 {
		return nil, errors.New("privguard 里没有可复查的公开仓库")
	}
	return out, nil
}

// started says whether privguard has read the repository before. Without that
// it would send the whole tree to the model, which the daily job never does.
func (r runner) started(name string) bool {
	var s struct {
		Position struct {
			Done string `json:"done"`
		} `json:"position"`
	}
	b, err := os.ReadFile(filepath.Join(r.cfg.Home, "review", name+".json"))
	return err == nil && json.Unmarshal(b, &s) == nil && s.Position.Done != ""
}

type result struct {
	findings, unread []string
	unreviewed       []string
	cost             float64
	failure          string // "" when the repository was reviewed
	retry            bool
}

// review runs privguard over one repository.
func (r runner) review(ctx context.Context, p repo) result {
	var res result
	if !r.started(p.Name) {
		res.failure = "尚无起点，需先在本机建立（不做首次全量复查）"
		return res
	}
	costs, err := os.CreateTemp("", "privacy-cost-*")
	if err != nil {
		res.failure = "无法建立费用记录文件"
		return res
	}
	_ = costs.Close()
	defer func() { _ = os.Remove(costs.Name()) }()
	cmd := exec.CommandContext(ctx, r.cfg.Program, "review", "--home", r.cfg.Home, p.Path)
	cmd.WaitDelay = 10 * time.Second
	// The model command and claude are privguard's children: kill them with it.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.Env = append(cmd.Environ(), costEnv+"="+costs.Name(), "FOREMAN_HOME="+r.home)
	// privguard finds "foreman privacy-ask" beside this binary, whose directory
	// changes with every release.
	if self, err := os.Executable(); err == nil {
		cmd.Env = append(cmd.Env, "PATH="+filepath.Dir(self)+string(os.PathListSeparator)+os.Getenv("PATH"))
	}
	out, err := cmd.Output()
	res.cost = sumCosts(costs.Name())
	code := 0
	if exit := (*exec.ExitError)(nil); errors.As(err, &exit) {
		code = exit.ExitCode()
	} else if err != nil {
		res.failure = "无法运行 privguard"
		return res
	}
	res.parse(p.Name, string(out), code)
	return res
}

// parse reads what privguard printed and how it ended.
func (res *result) parse(name, out string, code int) {
	left, open := false, 0
	for _, line := range strings.Split(out, "\n") {
		if m := findingLine.FindStringSubmatch(line); m != nil {
			res.findings = append(res.findings, name+" "+m[1]+" "+m[2]+" ["+m[3]+"]")
			open++
		} else if m := goneLine.FindStringSubmatch(line); m != nil {
			res.findings = append(res.findings, name+" "+m[1]+" history ["+m[2]+"]")
		} else if m := skippedLine.FindStringSubmatch(line); m != nil {
			res.unreviewed = append(res.unreviewed, name+" "+m[1]+" ["+m[2]+"]")
		} else if m := unreadLine.FindStringSubmatch(line); m != nil {
			res.unread = append(res.unread, name+" "+m[1])
		}
		left = left || blocksLeft.MatchString(line)
	}
	switch {
	case code == 3:
		res.failure, res.retry = "模型没有给出可用回答（退出码 3）", true
	// Exit 4 with parts named as not reviewed and no block left will not change
	// by running again (D-667).
	case left && (code == 1 || code == 4) || code == 4 && len(res.unreviewed) == 0:
		res.failure, res.retry = "没有读完", true
	case code == 1 && open == 0:
		res.failure = "无法解析 privguard 的输出（退出码 1）"
	case code != 0 && code != 1 && code != 4:
		res.failure = fmt.Sprintf("privguard 出错（退出码 %d）", code)
	}
}

func sumCosts(path string) float64 {
	b, err := os.ReadFile(path)
	if err != nil {
		return 0
	}
	sum := 0.0
	for s := bufio.NewScanner(bytes.NewReader(b)); s.Scan(); {
		var c cost
		if json.Unmarshal(s.Bytes(), &c) == nil {
			sum += c.CostUSD
		}
	}
	return sum
}
