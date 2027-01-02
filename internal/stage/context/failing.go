package context

import "github.com/andrewrong/foreman/internal/faillog"

// FailingTests lists the failing tests a log names (faillog.FailingTests).
func FailingTests(out string) []string { return faillog.FailingTests(out) }
