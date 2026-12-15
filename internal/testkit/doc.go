// Package testkit holds test helpers that many packages would otherwise each
// write for themselves: running git with a fixed identity and a clean
// environment, writing files, and short temp directories (unix socket paths
// are short on macOS). Only _test.go files may import it (D-470, enforced by
// internal/repocheck); it never reads the wall clock.
package testkit
