// Package clicore holds the small helpers shared by the cli command packages
// and cmd/foreman (D-609).
package clicore

import "slices"

// WantsHelp reports whether args ask for usage (-h or --help), which must
// print it and do nothing (D-590).
func WantsHelp(args []string) bool {
	return slices.Contains(args, "-h") || slices.Contains(args, "--help")
}
