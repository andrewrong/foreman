#!/usr/bin/env bash
# Pre-push CI gate (D-115): a push to dev/v1 or main is refused unless GitHub shows the
# pushed commit's latest "test" workflow run completed and successful. Other refs
# (ci/**, task/**) and ref deletions pass unchecked. Fails closed: an unreachable or
# unreadable API answer refuses the push. Reads the public API without a token.
# Run by pre-commit at the pre-push stage, which sets PRE_COMMIT_REMOTE_BRANCH (the
# remote ref), PRE_COMMIT_TO_REF (the pushed sha) and PRE_COMMIT_REMOTE_URL.
# FOREMAN_GITHUB_API overrides the API base URL (tests).
set -uo pipefail
ref=${PRE_COMMIT_REMOTE_BRANCH:-}
sha=${PRE_COMMIT_TO_REF:-}
url=${PRE_COMMIT_REMOTE_URL:-}
api=${FOREMAN_GITHUB_API:-https://api.github.com}

case "$ref" in refs/heads/dev/v1 | refs/heads/main) ;; *) exit 0 ;; esac
case "$sha" in "" | 0000000000000000000000000000000000000000) exit 0 ;; esac # deletion

refuse() {
  echo "push refused: ${1}; push the commit to ci/<name> first and wait for green, then push again" >&2
  exit 1
}

[[ $sha =~ ^[0-9a-f]{40}$ ]] || refuse "cannot resolve pushed commit '$sha'"
slug=$(printf '%s' "$url" | sed -E 's#^(https?://([^/@]+@)?github\.com/|ssh://git@github\.com/|git@github\.com:)##; s#\.git/?$##')
[[ $slug =~ ^[A-Za-z0-9._-]+/[A-Za-z0-9._-]+$ ]] || refuse "cannot derive owner/repo from the remote URL"

body=$(mktemp) && trap 'rm -f "$body"' EXIT
code=$(curl -sS --max-time 20 -o "$body" -w '%{http_code}' -H 'Accept: application/vnd.github+json' \
  "$api/repos/$slug/actions/runs?head_sha=$sha&per_page=100" 2>/dev/null) || refuse "GitHub API unreachable"
[ "$code" = 200 ] || refuse "GitHub API answered $code"

# Of the "test" workflow runs on the commit only the newest (highest run id) counts,
# as Current() in internal/stage/context does; it must be completed and successful.
verdict=$(jq -r '[.workflow_runs[] | select(.name == "test")] | if length == 0 then "none"
  else max_by(.id) | if .status == "completed" and .conclusion == "success" then "ok" else "not green: \(.status)/\(.conclusion)" end end' "$body" 2>/dev/null) \
  || refuse "unreadable GitHub API answer"
case "$verdict" in
  ok) exit 0 ;;
  none) refuse "no test run for ${sha:0:7} on GitHub" ;;
  *) refuse "latest test run for ${sha:0:7} is $verdict" ;;
esac
