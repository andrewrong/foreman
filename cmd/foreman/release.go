package main

import (
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/andrewrong/foreman/internal/keeper/deploy"
)

const releaseUsage = "usage: foreman release assemble --src <checkout> <release-dir>"

// runRelease is `foreman release assemble --src <checkout> <release-dir>`
// (D-525): the keeper runs it from the release it has just installed, so what
// a release of foreman contains is defined by the version being deployed and
// not by the (previous) version that deploys it. It copies every item of
// deploy.SelfArtifacts that the release lacks from the checkout (an item that
// is already there, such as this running binary, is left alone) and fails when
// the checkout cannot supply one, which keeps the keeper from switching to it.
func runRelease(args []string, stdout, stderr io.Writer) int {
	if len(args) != 4 || args[0] != "assemble" || args[1] != "--src" {
		fmt.Fprintln(stderr, releaseUsage)
		return 2
	}
	src, rel := args[2], args[3]
	for _, a := range deploy.SelfArtifacts() {
		if _, err := os.Lstat(filepath.Join(rel, a)); err == nil {
			continue
		}
		if err := deploy.CopyTree(filepath.Join(src, a), filepath.Join(rel, a)); err != nil {
			fmt.Fprintf(stderr, "foreman release assemble: %s: %v\n", a, err)
			return 1
		}
	}
	return 0
}
