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
// block as the default branch has it (D-721).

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

// sameBlock reports whether old has the block that a finding of kind at
// start..end of now is on, as it stands: a private key to its first END line,
// anything else, and a key without one, to the end of the file.
func sameBlock(kind, now, old string, start, end int) bool {
	lines := strings.Split(now, "\n")
	if start < 1 || max(start, end) > len(lines) {
		return false
	}
	if kind == privateKey {
		if n := slices.IndexFunc(lines[start-1:], func(l string) bool { return strings.Contains(l, "-----END") }); n >= 0 {
			return holds(old, block(now, start, max(start+n, end)))
		}
	}
	return strings.HasSuffix("\n"+old, "\n"+block(now, start, len(lines)))
}

// holds reports whether body has all of lines, together and in that order.
func holds(body, lines string) bool {
	return lines != "" && strings.Contains("\n"+body+"\n", "\n"+lines+"\n")
}

// changedWithMark are the files that differ between trusted and head and hold
// one of marks at head; a new file is all added lines, which are read anyway. What a commit deletes or moves into an old block is on
// no added line, so these are read whole.
func changedWithMark(git func(args ...string) (string, error), trusted, head string, marks ...string) ([]string, error) {
	args := []string{"grep", "-lzaF"}
	for _, m := range marks {
		args = append(args, "-e", m)
	}
	have, err := git(append(args, head)...)
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 1 { // no file has one
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	changed, err := git("diff", "--name-only", "-z", "--no-renames", "--diff-filter=a", "--ignore-submodules=none", trusted, head)
	if err != nil {
		return nil, err
	}
	names := strings.Split(changed, "\x00")
	var out []string
	for _, f := range strings.Split(have, "\x00") {
		if name := strings.TrimPrefix(f, head+":"); name != "" && slices.Contains(names, name) {
			out = append(out, name)
		}
	}
	return out, nil
}

// atHead scans the files of changedWithMark whole: they are all that the last of
// two commits made for it adds, so that the config's paths apply.
func (s leakScan) atHead(trusted, head string) ([]leak, error) {
	paths, err := changedWithMark(func(args ...string) (string, error) { return s.output(s.gitDir, args...) }, trusted, head, gitleaksMark)
	if err != nil || len(paths) == 0 {
		return nil, err
	}
	s.env = append(slices.Clip(s.env), "GIT_INDEX_FILE="+s.scratch+"/index", "GIT_DIR="+s.gitDir, "GIT_WORK_TREE="+s.scratch) // update-index asks for one
	if _, err := s.git(s.gitDir, "read-tree", head); err != nil {
		return nil, err
	}
	if _, err := s.git(s.gitDir, append([]string{"update-index", "--force-remove", "--"}, paths...)...); err != nil {
		return nil, err
	}
	rest, err := s.git(s.gitDir, "write-tree")
	if err != nil {
		return nil, err
	}
	if rest, err = s.git(s.gitDir, "commit-tree", rest, "-m", "gate"); err != nil {
		return nil, err
	}
	all, err := s.git(s.gitDir, "commit-tree", head+"^{tree}", "-p", rest, "-m", "gate")
	if err != nil {
		return nil, err
	}
	found, err := s.log(fmt.Sprintf("-1 %s", all))
	return slices.DeleteFunc(found, func(f leak) bool {
		return !s.spans(f) || !strings.Contains(s.blockAt(head, f), gitleaksMark)
	}), err
}

func (s leakScan) spans(f leak) bool { return severalLines(f.RuleID) || s.project[f.RuleID] }
