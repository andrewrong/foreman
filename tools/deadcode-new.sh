#!/usr/bin/env bash
# Print unreachable funcs this tree introduced vs. its merge-base with a base
# ref (default origin/dev/v1). Same rule as ship's dead-code gate
# (internal/ops/ship/gate/quality.go deadReport/dead): `deadcode -test ./...`,
# line numbers dropped, sealed-interface marker methods (isXxx) ignored.
# Exit 1 when there are new ones: delete them or wire them up before commit.
# Usage: tools/deadcode-new.sh [base-ref]
set -euo pipefail
base_ref=${1:-origin/dev/v1}
top=$(git rev-parse --show-toplevel)
common=$(cd "$top" && cd "$(git rev-parse --git-common-dir)/.." && pwd)
bin=${DEADCODE:-}
for c in "$top/.local/tools/bin/deadcode" "$common/.local/tools/bin/deadcode"; do
  [ -n "$bin" ] || { [ -x "$c" ] && bin=$c; }
done
[ -n "$bin" ] || bin=$(command -v deadcode || true)
[ -n "$bin" ] || { echo "no deadcode binary (set DEADCODE=)" >&2; exit 2; }
base=$(git merge-base "$base_ref" HEAD)
tmp=$(mktemp -d "${TMPDIR:-/tmp}/deadnew.XXXXXX")
trap 'git worktree remove --force "$tmp/base" >/dev/null 2>&1 || true; git worktree prune; rm -rf "$tmp"' EXIT
report() { # $1 = dir
  { (cd "$1" && "$bin" -test ./... 2>/dev/null || true) |
    grep ': unreachable func: ' |
    grep -Ev 'unreachable func: [A-Za-z0-9_.]*\bis[A-Z][A-Za-z0-9_]*$' |
    sed -E 's/^([^:]+):[0-9]+:[0-9]+: /\1: /' | sort -u; } || true
}
git worktree add -q --detach "$tmp/base" "$base"
report "$tmp/base" >"$tmp/old"
report "$top" >"$tmp/new"
fresh=$(comm -13 "$tmp/old" "$tmp/new")
if [ -n "$fresh" ]; then
  echo "new unreachable funcs vs ${base:0:7} (delete them or wire them up):" >&2
  echo "$fresh" | sed 's/^/  /' >&2
  exit 1
fi
echo "no new unreachable funcs vs ${base:0:7}"
