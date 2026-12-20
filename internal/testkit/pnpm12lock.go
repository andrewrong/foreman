package testkit

import _ "embed"

// Pnpm12TwoDocLock is the pnpm-lock.yaml pnpm 12.30.1 wrote for a root plus a
// "web" workspace member (D-557): two YAML documents. The first is the pnpm
// self-install with only importer ".", the workspace importers are in the
// second. Tests of every package that reads lockfiles share this one copy.
//
//go:embed testdata/pnpm12-two-documents.pnpm-lock.yaml
var Pnpm12TwoDocLock string
