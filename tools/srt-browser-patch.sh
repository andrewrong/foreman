#!/bin/sh
# Builds the srt copy that refuses to start the browsers of /Applications (D-712).
#
# A browser of /Applications crashes inside the sandbox and macOS shows the owner
# a pop-up. srt (@anthropic-ai/sandbox-runtime, tested with 0.78) has no setting
# that denies an exec, so this copies the node_modules tree that holds srt and
# adds the exec deny a requirement window has (internal/ops/window/profile.go)
# right after the "(allow ipc-posix-shm)" line of the profile. Nothing else is
# changed; the original install is left alone. It can be run on a copy made by
# tools/srt-sysv-patch.sh or tools/srt-depdirs-patch.sh.
#
# usage: srt-browser-patch.sh <srt executable> <new empty dir>
# prints the path to put in runtime.toml sandbox.srt_path (or srt_sysv_path).
set -eu
[ $# -eq 2 ] || { echo "usage: $0 <srt executable> <new dir>" >&2; exit 2; }
srt=$1
dest=$2
[ -e "$dest" ] && { echo "$dest exists; give a new directory" >&2; exit 1; }

real=$(python3 -c 'import os,sys; print(os.path.realpath(sys.argv[1]))' "$srt")
nm=$real
while [ "$nm" != "/" ] && [ "$(basename "$nm")" != node_modules ]; do nm=$(dirname "$nm"); done
[ "$nm" != "/" ] || { echo "$srt is not inside a node_modules tree" >&2; exit 1; }
[ -e "$nm/.bin/srt" ] || { echo "$nm/.bin/srt not found" >&2; exit 1; }

mkdir -p "$dest"
cp -R "$nm" "$dest/node_modules"
f="$dest/node_modules/@anthropic-ai/sandbox-runtime/dist/sandbox/macos-sandbox-utils.js"
python3 -I - "$f" <<'EOF' || { rm -rf "$dest"; exit 1; }
import sys
p = sys.argv[1]
s = open(p).read()
a = "'(allow ipc-posix-shm)'"
if s.count(a) != 1:
    sys.exit("profile line %s not found exactly once in %s; srt changed, re-vet the patch" % (a, p))
rule = '(deny process-exec* (regex #"^/Applications/(Google Chrome( Canary)?|Chromium|Microsoft Edge|Brave Browser)[.]app/"))'
open(p, "w").write(s.replace(a, a + ", '" + rule + "'"))
EOF
echo "$dest/node_modules/.bin/srt"
