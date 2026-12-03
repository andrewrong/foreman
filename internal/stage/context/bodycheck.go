package context

// BodyCheckResult is what a project's pr.body_check command (D-165) said.
// Passed is exit code 0. Output is the combined stdout and stderr, redacted
// (C-09) and cut to its last lines. It lives here because both stage/check
// (which runs the command) and stage/integrate (which holds the PR on a
// failure) need it and siblings may not import each other (MD-11).
type BodyCheckResult struct {
	Passed bool
	Code   int
	Output string
	// Stdout is the standard output alone, redacted and cut to its first
	// 8 KB; pr.body_derive (D-258) reads its lines, where stderr must not
	// become body text.
	Stdout string
}
