#!/usr/bin/env bash
# Prints the Go packages one CI test shard runs (.github/workflows/test.yml, job test-shard).
# Usage: tools/ci/shard-packages.sh <shard>
#
# The heavy packages sit in shards of their own, grouped by measured wall time under -race
# (run 46790706846, seconds): e2e/merge 117, e2e/retry 79, internal/app 77, e2e/loop 73,
# e2e 64, e2e/live 19. D-416 then split the blueprint tests of e2e into e2e (still the
# remainder), e2e/bpsession and e2e/bpfault, roughly a third of its time each. Everything not named here lands in "rest", so a new package is
# always tested; move a package out of "rest" only when its time asks for it.
set -euo pipefail

mod=$(go list -m)
shard=${1:?usage: shard-packages.sh <shard>}

# Module-relative package patterns of a shard other than "rest"; a trailing /... takes the subtree.
patterns() {
  case $1 in
    merge) echo "internal/app/e2e/merge" ;;
    retry) echo "internal/app/e2e/retry internal/app/e2e/live" ;;
    loop) echo "internal/app/e2e/loop internal/app/e2e/bpfault" ;;
    app) echo "internal/app internal/app/e2e internal/app/e2e/bpsession" ;;
    stage-sandbox) echo "internal/stage/... internal/sandbox/..." ;;
    *) return 1 ;;
  esac
}
named="merge retry loop app stage-sandbox"

matches() { # package pattern-list
  local pkg=${1#"$mod"/} p
  for p in $2; do
    case $p in
      */...) if [[ $pkg == "${p%/...}" || $pkg == "${p%/...}"/* ]]; then return 0; fi ;;
      *) if [[ $pkg == "$p" ]]; then return 0; fi ;;
    esac
  done
  return 1
}

if [[ $shard == rest ]]; then
  every=""
  for s in $named; do every="$every $(patterns "$s")"; done
  want=0
else
  every=$(patterns "$shard") || { echo "unknown shard: $shard" >&2; exit 2; }
  want=1
fi

while read -r pkg; do
  if matches "$pkg" "$every"; then hit=1; else hit=0; fi
  if [[ $hit == "$want" ]]; then echo "$pkg"; fi
done < <(go list ./...)
