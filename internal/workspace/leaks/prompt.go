package leaks

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/andrewrong/privguard"
)

// PromptCheck is the check of pull request text (D-708, D-714) for a prompt
// bound for an outside service (D-711): the owner's and every project's word
// lists, privguard's rules and gitleaks.
type PromptCheck struct {
	Terms string // the owner's word list
	// Projects is the path of a project's word list, "*" standing for the name.
	Projects string
	Project  string // of the window that asks
	Own      []string
	Scanner  Scanner
}

// promptScanLimit bounds the gitleaks run over one prompt.
const promptScanLimit = time.Minute

// Check sends nothing on a finding, on unusable lists or when a scan did not
// happen; no allow mark counts. The error names kinds, never a value.
func (c PromptCheck) Check(text string) error {
	lists, err := c.lists()
	if err != nil {
		return fmt.Errorf("敏感词表不可用，提示词没有发送（owner 动作：修好词表）：%w", err)
	}
	terms, err := LoadTerms(lists...)
	if err != nil {
		return errors.New("敏感词表读不出来，提示词没有发送")
	}
	rules, err := NewScanner(privguard.Config{Literals: terms, OwnSecrets: c.Own, NoMarkers: true})
	if err != nil {
		return errors.New("扫描规则装不起来，提示词没有发送")
	}
	var kinds []string
	if err := Safely(func() error {
		for _, f := range rules.ScanText("prompt", text) {
			kinds = append(kinds, f.Kind)
		}
		return nil
	}); err != nil {
		return errors.New("提示词扫描没有完成，没有发送")
	}
	ctx, cancel := context.WithTimeout(context.Background(), promptScanLimit) // real-clock: bounds an external program
	defer cancel()
	found, err := c.Scanner.Text(ctx, text)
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

// lists are the owner's word list and every project's: the caller says which
// window it is, so no one project's list decides what it may send. Each must
// pass the gate's test.
func (c PromptCheck) lists() ([]string, error) {
	found, err := filepath.Glob(c.Projects)
	if err != nil {
		return nil, err
	}
	names := []string{c.Project}
	before, after, _ := strings.Cut(c.Projects, "*")
	for _, p := range found {
		names = append(names, strings.TrimSuffix(strings.TrimPrefix(p, before), after))
	}
	lists := []string{c.Terms}
	for _, name := range names {
		gate := privguard.PushGate{TermsPath: c.Terms, ProjectTermsPath: before + name + after}
		if err := CheckLists(gate, name); err != nil {
			return nil, err
		}
		lists = append(lists, gate.ProjectTermsPath)
	}
	return lists, nil
}
