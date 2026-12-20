#!/bin/sh
# Builds the srt copy foreman starts for projects with access.sysv_ipc (D-313).
#
# srt (@anthropic-ai/sandbox-runtime, tested with 0.78) writes a seatbelt
# profile that allows only POSIX shared memory; there is no setting for System V
# IPC. This copies the node_modules tree that holds srt and adds
#   (allow ipc-sysv-shm) (allow ipc-sysv-sem)
# right after the "(allow ipc-posix-shm)" line of the profile. Nothing else is
# changed; the original install is left alone. For dependency installs that write
# node_modules/*/.vscode etc. see tools/srt-depdirs-patch.sh (D-545); it can be
# run on this copy.
#
# usage: srt-sysv-patch.sh <srt executable> <new empty dir>
# prints the path to put in runtime.toml sandbox.srt_sysv_path.
set -eu
[ $# -eq 2 ] || { echo "usage: $0 <srt executable> <new dir>" >&2; exit 2; }
srt=$1
dest=$2
[ -e "$dest" ] && { echo "$dest exists; give a new directory" >&2; exit 1; }

real=$(python3 -c 'import os,sys; print(os.path.realpath(sys.argv[1]))' "$srt")
# the node_modules directory that holds the package (siblings are its dependencies)
nm=$real
while [ "$nm" != "/" ] && [ "$(basename "$nm")" != node_modules ]; do nm=$(dirname "$nm"); done
[ "$nm" != "/" ] || { echo "$srt is not inside a node_modules tree" >&2; exit 1; }
bin=$(ls "$nm/.bin/srt" 2>/dev/null || true)
[ -n "$bin" ] || { echo "$nm/.bin/srt not found" >&2; exit 1; }

mkdir -p "$dest"
cp -R "$nm" "$dest/node_modules"
f="$dest/node_modules/@anthropic-ai/sandbox-runtime/dist/sandbox/macos-sandbox-utils.js"
[ "$(grep -c "'(allow ipc-posix-shm)'" "$f")" = 1 ] || { echo "profile line '(allow ipc-posix-shm)' not found exactly once in $f; srt changed, re-vet the patch" >&2; rm -rf "$dest"; exit 1; }
python3 -I - "$f" <<'EOF'
import sys
p = sys.argv[1]
s = open(p).read()
a = "'(allow ipc-posix-shm)'"
s = s.replace(a, a + ", '(allow ipc-sysv-shm)', '(allow ipc-sysv-sem)'")
open(p, "w").write(s)
EOF
echo "$dest/node_modules/.bin/srt"
