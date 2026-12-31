package leaks

import (
	"errors"
	"fmt"
	"os/exec"
	"regexp/syntax"
	"slices"
	"strings"

	"github.com/BurntSushi/toml"
)

// A match that can go on over several lines need not hold all of the content:
// where a key, a command or a document ends cannot be told for certain. No new
// mark on such a finding is ever approved, and an old one holds only for the
// block as the default branch has it, in whichever file (D-721).

// privateKey is the kind of a private key in both scanners.
const privateKey = "private-key"

// severalLines reports whether kind, of privguard or of gitleaks' own rules, can
// take in more than a line break next to a value.
func severalLines(kind string) bool {
	switch kind {
	case privateKey, "curl-auth-header", "curl-auth-user", "kubernetes-secret-yaml",
		"jwt-base64", "nuget-config-password", "freemius-secret-key":
		return true
	}
	return false
}

// projectSpans are the rules of a gitleaks config that can match a line break,
// or are made of several matches.
func projectSpans(config string) (map[string]bool, error) {
	var c struct {
		Rules []struct {
			ID, Regex string
			Required  []any
		}
	}
	if _, err := toml.Decode(config, &c); err != nil {
		return nil, errors.New("privacy gate: the default branch's .gitleaks.toml cannot be read") // the cause may quote it
	}
	out := map[string]bool{}
	for _, r := range c.Rules {
		re, err := syntax.Parse(r.Regex, syntax.Perl)
		if err != nil || len(r.Required) > 0 || takesLineBreak(re) {
			out[r.ID] = true
		}
	}
	return out, nil
}

func takesLineBreak(re *syntax.Regexp) bool {
	switch re.Op {
	case syntax.OpAnyChar:
		return true
	case syntax.OpLiteral:
		return slices.Contains(re.Rune, '\n')
	case syntax.OpCharClass:
		for i := 0; i < len(re.Rune); i += 2 {
			if re.Rune[i] <= '\n' && '\n' <= re.Rune[i+1] {
				return true
			}
		}
	}
	return slices.ContainsFunc(re.Sub, takesLineBreak)
}

// holds reports whether body has all of lines, together and in that order.
func holds(body, lines string) bool {
	return lines != "" && strings.Contains("\n"+body+"\n", "\n"+lines+"\n")
}

// unixLines is body with LF line ends: other line ends are no other content.
func unixLines(body string) string { return strings.ReplaceAll(body, "\r\n", "\n") }

// changedFiles are the files that differ between trusted and head, as each of
// the two has them: path to blob.
func changedFiles(git func(args ...string) (string, error), trusted, head string) (old, now map[string]string, err error) {
	raw, err := git("diff-tree", "-r", "-z", "--no-renames", trusted, head, "--")
	if err != nil {
		return nil, nil, err
	}
	old, now = map[string]string{}, map[string]string{}
	fields := strings.Split(raw, "\x00")
	for i := 0; i+1 < len(fields); i += 2 {
		f := strings.Fields(strings.TrimPrefix(fields[i], ":")) // oldmode newmode oldid newid status
		for side, files := range []map[string]string{old, now} {
			if mode := f[side]; mode != "000000" && mode != "160000" { // a submodule's id is no blob
				files[fields[i+1]] = f[2+side]
			}
		}
	}
	return old, now, nil
}

// holding keeps those of files, as rev has them, that match pattern.
func holding(git func(args ...string) (string, error), rev string, files map[string]string, pattern string) (map[string]string, error) {
	if len(files) == 0 {
		return nil, nil
	}
	have, err := git("grep", "-lzaiE", "-e", pattern, rev)
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 1 { // no file has one
		return nil, nil
	}
	out := map[string]string{}
	for _, f := range strings.Split(have, "\x00") {
		if name := strings.TrimPrefix(f, rev+":"); files[name] != "" {
			out[name] = files[name]
		}
	}
	return out, err
}

// canSpan is in every file in which a rule of severalLines finds something.
const canSpan = `-----BEGIN|curl|kind:[[:blank:]]*["']?secret|ZXlK|<add key=|secret_key`

// wholeFiles returns what the rules that can go on over several lines find in
// files, read whole as rev has them: a commit that adds them and nothing else
// is made for it, so that the config's paths apply.
func (s leakScan) wholeFiles(rev string, files map[string]string) ([]leak, error) {
	var err error
	if len(s.project) == 0 {
		files, err = holding(func(args ...string) (string, error) { return s.output(s.gitDir, args...) }, rev, files, canSpan)
	}
	if err != nil || len(files) == 0 {
		return nil, err
	}
	var index strings.Builder
	for path, blob := range files {
		fmt.Fprintf(&index, "100644 %s\t%s\x00", blob, path)
	}
	in := s
	in.env, in.stdin = append(slices.Clip(s.env), "GIT_INDEX_FILE="+s.scratch+"/index-"+rev), index.String()
	if _, err := in.git(s.gitDir, "update-index", "-z", "--index-info"); err != nil {
		return nil, err
	}
	tree, err := in.git(s.gitDir, "write-tree")
	if err != nil {
		return nil, err
	}
	all, err := s.git(s.gitDir, "commit-tree", tree, "-m", "gate")
	if err != nil {
		return nil, err
	}
	found, err := s.log("-1 " + all)
	return slices.DeleteFunc(found, func(f leak) bool { return !s.spans(f) }), err
}

// oldAndNew returns the blocks the default branch has in the files changed
// since, and the finds in those files at head that are none of them. more says
// that the scans of the commits have such a find already.
func (s leakScan) oldAndNew(trusted, head string, more bool) (old map[string]bool, fresh []leak, err error) {
	was, now, err := changedFiles(func(args ...string) (string, error) { return s.output(s.gitDir, args...) }, trusted, head)
	if err != nil {
		return nil, nil, err
	}
	fresh, err = s.wholeFiles(head, now)
	if err != nil || len(fresh) == 0 && !more {
		return nil, nil, err
	}
	have, err := s.wholeFiles(trusted, was)
	old = map[string]bool{}
	for _, f := range have {
		old[s.whole(trusted, f)] = true
	}
	return old, slices.DeleteFunc(fresh, func(f leak) bool { return old[s.whole(head, f)] }), err
}

// whole is the block of f, a find of a rule of s.spans, whatever its file. A
// private key is found with its END line. Anything else is found by its first
// value only, so that a marked one is all lines to the end of the file: the
// mark is for values the scanner does not show.
func (s leakScan) whole(rev string, f leak) string {
	body := unixLines(s.fileAt(rev, f.File))
	text := block(body, f.StartLine, f.EndLine)
	if f.RuleID != privateKey && strings.Contains(text, gitleaksMark) {
		text = block(body, f.StartLine, strings.Count(body, "\n")+1)
	}
	return f.RuleID + "\n" + text
}

func (s leakScan) spans(f leak) bool { return severalLines(f.RuleID) || s.project[f.RuleID] }

// begin is in the first line of every private key.
const begin = "-----BEGIN"

// keyBlocks are the private keys of body by the number of their first line,
// each to its first END line or, without one, to the end of the file.
func keyBlocks(body string) map[int]string {
	lines, out := strings.Split(unixLines(body), "\n"), map[int]string{}
	for i, l := range lines {
		if strings.Contains(l, begin) {
			n := slices.IndexFunc(lines[i:], func(l string) bool { return strings.Contains(l, "-----END") })
			if n < 0 {
				n = len(lines) - i - 1
			}
			out[i+1] = strings.Join(lines[i:i+n+1], "\n")
		}
	}
	return out
}
