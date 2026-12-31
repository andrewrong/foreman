package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/andrewrong/foreman/internal/harness/agy"
	"github.com/andrewrong/foreman/internal/sandbox/launch"
	"github.com/andrewrong/foreman/internal/sandbox/policy"
	"github.com/andrewrong/foreman/internal/workspace/integrate"
	"github.com/andrewrong/foreman/internal/workspace/leaks"
	"github.com/andrewrong/privguard"
)

// agyHosts is all the Agy CLI may talk to (D-711): Google's APIs and sign-in.
func agyHosts() []string { return []string{"*.googleapis.com", "accounts.google.com"} }

// termLists are the owner's word list and every project's (D-711): the caller
// says which window it is, so no one project's list decides what it may send.
// Each must pass the gate's test.
func termLists(home, project string) ([]string, error) {
	pattern := ProjectTermsPath(home, "*")
	found, err := filepath.Glob(pattern)
	if err != nil {
		return nil, err
	}
	names := []string{project}
	before, after, _ := strings.Cut(pattern, "*")
	for _, p := range found {
		names = append(names, strings.TrimSuffix(strings.TrimPrefix(p, before), after))
	}
	lists := []string{TermsPath(home)}
	for _, name := range names {
		gate := privguard.PushGate{TermsPath: TermsPath(home), ProjectTermsPath: ProjectTermsPath(home, name)}
		if err := integrate.GateLists(gate, name); err != nil {
			return nil, err
		}
		lists = append(lists, gate.ProjectTermsPath)
	}
	return lists, nil
}

// promptScanLimit bounds the gitleaks run over one prompt.
const promptScanLimit = time.Minute

// checkPrompt is the check of pull request text (D-708) for a prompt
// bound for an outside service (D-711): the owner's and the project's word
// lists, privguard's rules and gitleaks. Any finding, unusable lists or a scan
// that did not happen sends nothing; no waiver or allow mark counts. The error
// names kinds, never a value.
func checkPrompt(cfg Config, project, text string) error {
	lists, err := termLists(cfg.Home, project)
	if err != nil {
		return fmt.Errorf("敏感词表不可用，提示词没有发送（owner 动作：修好词表）：%w", err)
	}
	terms, err := privguard.LoadTermsAll(lists...)
	if err != nil {
		return errors.New("敏感词表读不出来，提示词没有发送")
	}
	rules, err := privguard.New(privguard.Config{Literals: terms, OwnSecrets: cfg.OwnSecrets(), NoMarkers: true})
	if err != nil {
		return errors.New("扫描规则装不起来，提示词没有发送")
	}
	var kinds []string
	for _, f := range rules.ScanText("prompt", text) {
		kinds = append(kinds, f.Kind)
	}
	scanner, ok := cfg.Leaks.(leaks.Scanner)
	if !ok {
		scanner = leaks.Scanner{}
	}
	ctx, cancel := context.WithTimeout(context.Background(), promptScanLimit) // real-clock: bounds an external program
	defer cancel()
	found, err := scanner.Text(ctx, text)
	if err != nil {
		return errors.New("gitleaks 扫描没有完成，提示词没有发送")
	}
	for _, f := range found {
		kinds = append(kinds, f.RuleID)
	}
	if len(kinds) == 0 {
		return nil
	}
	slices.Sort(kinds)
	return fmt.Errorf("提示词里有不能发给外部服务的内容（种类：%s），提示词没有发送；删掉这些内容再问", strings.Join(slices.Compact(kinds), "、"))
}

// agyBox runs the Agy CLI under srt, where it reaches nothing but the call's
// own directory and the login (D-711).
type agyBox struct{ cfg Config }

// Run implements agy.Box.
func (b agyBox) Run(ctx context.Context, c agy.Call) error {
	program, err := exec.LookPath(c.Program)
	if err != nil {
		return err
	}
	if program, err = filepath.Abs(program); err != nil {
		return err
	}
	l, err := newLauncher(b.cfg)
	if err != nil {
		return err
	}
	owner, err := os.UserHomeDir()
	if err != nil {
		return fmt.Errorf("no owner home to keep out of the sandbox: %w", err)
	}
	if err := policy.DedicatedHome(c.Login, owner, b.cfg.Home, b.cfg.SecretsDir); err != nil {
		return err
	}
	p, err := l.Confined(ctx, policy.Confined{Program: program, Home: c.Home, Scratch: c.Scratch, Shared: c.Shared, Hosts: agyHosts(),
		OwnerHome: owner, ForemanHome: b.cfg.Home}, c.Args, launch.IO{Stdin: c.Stdin, Stdout: c.Stdout, Stderr: c.Stderr})
	if err != nil {
		return err
	}
	exit, err := p.Wait()
	// What the CLI left running in its group ends with the call; usually there
	// is nothing to end.
	_ = p.Kill()
	if err == nil && exit.Code != 0 {
		err = fmt.Errorf("exit status %d", exit.Code)
	}
	return err
}
