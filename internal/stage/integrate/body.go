package integrate

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// BodyProblems checks a pull request body against the project's
// pr.body_must_match (D-100 ③): every pattern must match somewhere in the
// body, ^ and $ at line boundaries (multi-line mode). The result is one reason
// per pattern that does not, worded for the integrate review's next context;
// it is empty when the body is acceptable. A pattern that does not compile is
// an error (the config loader rejects it earlier).
func BodyProblems(body string, patterns []string) ([]string, error) {
	body = strings.ReplaceAll(body, "\r\n", "\n")
	var out []string
	for _, p := range patterns {
		re, err := regexp.Compile("(?m)" + p)
		if err != nil {
			return nil, fmt.Errorf("pr.body_must_match %q: %w", p, err)
		}
		if !re.MatchString(body) {
			out = append(out, fmt.Sprintf("the pull request body must match /%s/ (check the project's pr.body_append)", p))
		}
	}
	return out, nil
}

// JoinBody is the body the pull request gets: the requirement's goal, then the
// extra lines the integrate review wrote (PF-RESULT pr_body_extra).
func JoinBody(goal, extra string) string {
	if strings.TrimSpace(extra) == "" {
		return goal
	}
	return strings.TrimRight(goal, "\n") + "\n\n" + strings.TrimSpace(extra) + "\n"
}

// ComposeBody is JoinBody(goal, extra) where extra is the project's
// pr.body_append with the commit lines applied (D-137): a PR-Body line
// replaces the append line of the same prefix (the text before the first ": "),
// and the other lines are added after it. Of several commit lines with one
// prefix the last wins.
func ComposeBody(goal, bodyAppend string, commitLines []string) string {
	prefix := func(l string) string {
		p, _, _ := strings.Cut(l, ": ")
		return strings.TrimSpace(p)
	}
	last := map[string]string{}
	var order []string // prefixes in the order of their last line
	for _, l := range commitLines {
		l = strings.TrimSpace(l)
		if l == "" {
			continue
		}
		p := prefix(l)
		if _, ok := last[p]; ok {
			order = slices.DeleteFunc(order, func(o string) bool { return o == p })
		}
		last[p] = l
		order = append(order, p)
	}
	used := map[string]bool{}
	var out []string
	for _, l := range strings.Split(strings.TrimSpace(bodyAppend), "\n") {
		if repl, ok := last[prefix(l)]; ok && strings.TrimSpace(l) != "" {
			if !used[prefix(l)] {
				out = append(out, repl)
				used[prefix(l)] = true
			}
			continue
		}
		out = append(out, l)
	}
	for _, p := range order {
		if !used[p] {
			out = append(out, last[p])
		}
	}
	return JoinBody(goal, strings.Join(out, "\n"))
}

// SameBody reports whether two bodies are the same text for GitHub: line
// endings and surrounding blank space do not count.
func SameBody(a, b string) bool {
	norm := func(s string) string { return strings.TrimSpace(strings.ReplaceAll(s, "\r\n", "\n")) }
	return norm(a) == norm(b)
}
