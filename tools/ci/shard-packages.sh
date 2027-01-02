#!/usr/bin/env bash
# Prints the Go packages one CI test shard runs (.github/workflows/test.yml, job test-shard).
# Usage: tools/ci/shard-packages.sh <shard>
#
# Each heavy package sits in a shard of its own (D-627), so none waits for another on the same runner;
# the aim is no package above about 120s, well under the 180s of C-06. Measured wall time under -race
# (run 46790706846, seconds): e2e/merge 117, e2e/retry 79, internal/app 77, e2e/loop 73, e2e 64,
# e2e/live 19 (e2e/live is light and shares the retry shard). e2e/loop was split into e2e/loop and
# e2e/notice by D-627; notice, bpfault and bpsession have not been measured on their own.
# e2e/quota (quota and model tier scenarios, split out of e2e to keep it under 110s) shares bpsession.
# Earlier: D-520 (run 50263397935, three heavy packages on one runner measured 192s and 172s) and
# internal/app beside bpsession at 180.7s (run 50700472632). Everything not named here lands in
# "rest", so a new package is always tested; move a package out of "rest" only when its time asks for it.
# "rest" then set the wall time of the run (305s job, run 51801799609), so D-627 moved part of it to
# "prod-api". Its package times there: prod/tools 110, pipeline/state/blueprint 102 (stays in "rest"),
# app/failure 86, api/server 56, app/draft 47, ops/ship 31; "rest" keeps gofmt and go vet.
# D-737: cli/shipcmd has a shard of its own (152-232s in "rest", run 53243502093).
set -euo pipefail

mod=$(go list -m)
shard=${1:?usage: shard-packages.sh <shard>}

# Module-relative package patterns of a shard other than "rest"; a trailing /... takes the subtree.
patterns() {
  case $1 in
    merge) echo "internal/app/e2e/merge" ;;
    retry) echo "internal/app/e2e/retry internal/app/e2e/live" ;;
    loop) echo "internal/app/e2e/loop" ;;
    notice) echo "internal/app/e2e/notice" ;;
    bpfault) echo "internal/app/e2e/bpfault" ;;
    bpsession) echo "internal/app/e2e/bpsession internal/app/e2e/quota" ;;
    app) echo "internal/app" ;;
    e2e) echo "internal/app/e2e" ;;
    stage-sandbox) echo "internal/stage/... internal/sandbox/..." ;;
    prod-api) echo "internal/prod/... internal/api/... internal/app/failure internal/app/draft internal/ops/ship/..." ;;
    ship) echo "internal/cli/shipcmd" ;;
    *) return 1 ;;
  esac
}
named="merge retry loop notice bpfault bpsession app e2e stage-sandbox prod-api ship"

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
