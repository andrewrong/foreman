package integrate

import (
	"fmt"
	"regexp"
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
