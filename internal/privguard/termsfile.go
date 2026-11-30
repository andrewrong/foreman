package privguard

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// GlobalTermsTemplate is the comment-only content of a global terms list
// created by foremand (CF-13, OB-4). It is owner-facing text, so it is Chinese.
const GlobalTermsTemplate = `# 全局敏感词表：对所有项目的 GitHub 出站内容生效（推送的提交、PR 标题与正文、合并信息）。
# 每行一个词或短语；以 # 开头的行是注释，空行忽略。
# 匹配整词，不区分大小写；与各项目自己的词表合并使用。
# 不要加入在公开代码里已广泛使用的词，否则正常提交也会被拦下。
# 没有敏感词时保持本文件只有注释。
`

// ProjectTermsTemplate is the comment-only content of a project terms list
// created by foremand (OB-5).
const ProjectTermsTemplate = `# 本项目敏感词表：只对本项目的 GitHub 出站内容生效（推送的提交、PR 标题与正文、合并信息），
# 与全局词表（sensitive-terms.txt）合并使用。
# 每行一个词或短语；以 # 开头的行是注释，空行忽略。
# 匹配整词，不区分大小写。
# 不要加入在公开代码里已广泛使用的词，否则正常提交也会被拦下。
# 本项目没有额外敏感词时保持本文件只有注释；在 owner 确认前，foreman status 会提示"未经 owner 确认"，不阻断。
`

// EnsureTermsFile creates the terms list at path from template when it does
// not exist (mode 0600) and reports whether it did. An existing file is never
// touched, whatever it holds. The parent directory is made when missing.
func EnsureTermsFile(path, template string) (bool, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return false, fmt.Errorf("privguard: create terms directory: %w", scrubPathErr(err))
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if errors.Is(err, os.ErrExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("privguard: create terms file: %w", scrubPathErr(err))
	}
	_, werr := f.WriteString(template)
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	if werr != nil {
		return true, fmt.Errorf("privguard: write terms file: %w", werr)
	}
	return true, nil
}

// LoadTermsAll is the union of the lists at paths, in order; an empty path is
// skipped. A missing file is an empty list (LoadTerms); an unreadable one is
// an error, so the check that needs the terms fails closed.
func LoadTermsAll(paths ...string) ([]string, error) {
	var out []string
	for _, p := range paths {
		if p == "" {
			continue
		}
		terms, err := LoadTerms(p)
		if err != nil {
			return nil, err
		}
		out = append(out, terms...)
	}
	return out, nil
}

// TermsState is what a terms file holds, for the onboarding checks.
type TermsState int

// The states of a terms file.
const (
	TermsMissing    TermsState = iota // no such file
	TermsUnreadable                   // exists but cannot be read, or is over the size bound
	TermsEmpty                        // only comments and blank lines: not confirmed by the owner (OB-5)
	TermsFilled                       // at least one term line
)

// StateOfTerms reads the terms file at path and says whether it has any term
// line. It decides by content, not by comparing with a template: a file the
// owner wrote by hand with comments only is also TermsEmpty.
func StateOfTerms(path string) TermsState {
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		return TermsMissing
	}
	terms, err := LoadTerms(path)
	switch {
	case err != nil:
		return TermsUnreadable
	case len(strings.Join(terms, "")) == 0:
		return TermsEmpty
	}
	return TermsFilled
}
