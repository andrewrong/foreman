#!/usr/bin/env bash
# Prints "false" when the commits over origin/dev/v1 touch nothing the web job's
# build and browser check depend on, "true" otherwise (D-627). Whenever it cannot
# tell (no base ref, no common ancestor, nothing over the base) it prints "true".
# Needs the full history (actions/checkout fetch-depth: 0). Runs from the
# repository root (.github/workflows/test.yml, job web).
set -uo pipefail

full() { echo true; exit 0; }

base=$(git merge-base origin/dev/v1 HEAD 2>/dev/null) || full
# --no-renames lists both sides of a move.
files=$(git -c core.quotePath=false diff --no-renames --name-only "$base" HEAD) || full
[[ -n $files ]] || full

while IFS= read -r f; do
  case $f in
    web/* | contracts/* | package.json | pnpm-* | .npmrc | .gitattributes) full ;;
    .github/workflows/test.yml | tools/ci/web-changed.sh) full ;;
  esac
done <<<"$files"
echo false
