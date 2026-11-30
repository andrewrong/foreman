#!/usr/bin/env bash
# Reads `go test -json` events on stdin and prints GitHub workflow commands: one ::error
# annotation per failing test, titled with the test name and holding its assertion lines,
# so that a single check-runs/<job>/annotations call shows what failed. A package that
# failed with no failing test (build error, panic outside a test, timeout) gets one
# titled by package. GitHub shows at most 10 error annotations per step; the tenth says
# how many more failed. Lines that are not JSON are skipped.
set -euo pipefail
jq -Rrn '
def esc: gsub("%"; "%25") | gsub("\r"; "%0D") | gsub("\n"; "%0A");
def esct: esc | gsub(":"; "%3A") | gsub(","; "%2C");
# Output lines that are not the runner bookkeeping.
def keep: select((test("^(=== |--- |\\s*--- |PASS|FAIL|ok  )") | not) and (. != "\n"));

[inputs | fromjson?] as $ev
| ($ev | map(select(.Action == "output" and .Output != null)) | group_by([.Package, .Test])
   | map({key: (.[0].Package + "\u0000" + (.[0].Test // "")), value: (map(.Output) | join(""))}) | from_entries) as $out
# Compiler output arrives as build-output events keyed by import path ("pkg [pkg.test]").
| ($ev | map(select(.Action == "build-output")) | group_by(.ImportPath)
   | map({key: (.[0].ImportPath | split(" ")[0]), value: (map(.Output) | join(""))}) | from_entries) as $build
| ($ev | map(select(.Action == "fail" and .Test != null)) | unique_by([.Package, .Test])) as $failed
# A parent test whose subtest failed adds nothing: the subtest carries the assertion.
| ($failed | map(select(. as $p | $failed | any(.Package == $p.Package and (.Test | startswith($p.Test + "/"))) | not))) as $tests
| ($ev | map(select(.Action == "fail" and .Test == null).Package) | unique) as $pkgs
| ($tests | map(.Package) | unique) as $pkgs_with_tests
| ( [ $tests[] | {title: .Test, pkg: .Package,
      text: ($out[.Package + "\u0000" + .Test] // "")} ]
    + [ $pkgs[] | select(. as $p | $pkgs_with_tests | index($p) | not)
        | {title: ("package " + .), pkg: ., text: (($build[.] // "") + ($out[. + "\u0000"] // ""))} ] ) as $items
| ($items | length) as $n
| $items | to_entries[]
| if .key < 9 or $n == 10 then
    .value as $v
    | ($v.text | split("\n") | map(select(length > 0) | keep) | join("\n")) as $lines
    | "::error title=\($v.title | esct)::\(("[" + $v.pkg + "]\n" + ($lines | .[0:3000])) | esc)"
  elif .key == 9 then
    "::error title=more failures::\(($n - 9) | tostring) more failing tests or packages; see the job log"
  else empty end
'
