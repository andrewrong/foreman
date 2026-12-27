package check

// A `go test -run <pattern>` that matches no test prints "no tests to run" and
// exits 0, so an acceptance item naming a test the coder never wrote passed
// vacuously (D-272). The check stage therefore reads which tests the command
// ran (go test -v prints "=== RUN" for each) and fails the item when a name of
// the -run pattern ran in no package (model.Unmatched reads the log).

// goTestTrace is a shell function that stands in for `go` in the item's shell
// (D-453). `go test` runs with -v and its output reaches the command's stdout
// untouched (so `go test -run X -v | grep -q PASS` still sees it), while the
// "=== RUN" lines (or -json run events) are copied to stderr (plain shell, no /dev paths for the sandbox to refuse), which lands in
// the log whatever the command does with stdout. Before D-453 only -v was
// added, so a pipeline swallowed the lines and an existing test was called
// missing. The exit status is go's own. Other go subcommands run as they are.
const goTestTrace = `foreman_tee_runs() { while IFS= read -r l; do printf '%s\n' "$l"; ` +
	`case $l in '=== RUN'*|*'"Action":"run"'*) printf '%s\n' "$l" >&2;; esac; done; }; ` + // a case inside $( ) breaks old bash
	`go() { if [ "$1" != test ]; then command go "$@"; return; fi; shift; ` +
	`{ rc=$( { { command go test -v "$@"; echo $? >&3; } | foreman_tee_runs >&4; } 3>&1 ); } 4>&1; ` +
	`return "${rc:-1}"; }; `

// traceGoTests makes every `go test` of the command report its test runs.
func traceGoTests(cmd string) string { return goTestTrace + cmd }
