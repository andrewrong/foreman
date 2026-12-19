#!/bin/sh
# Builds the srt copy that lets dependency installs write into node_modules (D-545).
#
# srt (@anthropic-ai/sandbox-runtime, tested with 0.78) always denies writes to
# a fixed list of names (.vscode, .idea, .mcp.json, .gitmodules, shell rc files,
# .claude/commands, .claude/agents) anywhere beneath its working directory. A
# package that ships one of them (bun install of hash-wasm copies
# .vscode/settings.json) then fails with EPERM inside node_modules. This copies
# the node_modules tree that holds srt and adds one rule after srt's deny rules:
# those names stay writable when the path is beneath a node_modules directory,
# is inside a writable root, and no user denyWrite entry covers it. .git/hooks
# and .git/config stay denied everywhere, and a project's own .vscode, .idea or
# rc files outside node_modules stay denied. The original install is left alone.
#
# usage: srt-depdirs-patch.sh <srt executable> <new empty dir>
# prints the path to put in runtime.toml sandbox.srt_path.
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
anchor = "    rules.push(...renderRule('deny', ['file-write-unlink', 'file-write-create'], moveFilters, logTag));\n    return rules;\n"
if "DANGEROUS_FILES" not in s:
    sys.exit("DANGEROUS_FILES not found in %s; srt changed, re-vet the patch" % p)
if s.count(anchor) != 1:
    sys.exit("generateWriteRules tail not found exactly once in %s; srt changed, re-vet the patch" % p)
add = r"""    rules.push(...renderRule('deny', ['file-write-unlink', 'file-write-create'], moveFilters, logTag));
    // foreman D-545: dependency installs may write the mandatory-deny names beneath node_modules.
    if (allowFilters.size > 0) {
        const names = [...DANGEROUS_FILES, '.vscode', '.idea', '.claude/commands', '.claude/agents'].map(escapeRegexLiteral).join('|');
        const depRegex = `^${escapeRegexLiteral(normalizePathForSandbox(process.cwd(), { literal: true }))}/(.*/)?node_modules/(.*/)?(${names})(/.*)?$`;
        const userDeny = (config.denyWithinAllow || []).map(toPathEntry).map(denyPathFilter);
        const notUser = userDeny.length ? ` (require-not (require-any ${userDeny.join(' ')}))` : '';
        rules.push('(allow file-write* file-write-unlink file-write-create', `  (require-all (regex ${escapePath(depRegex)}) (require-any ${[...allowFilters].join(' ')})${notUser})`, `  (with message "${logTag}"))`);
    }
    return rules;
"""
s = s.replace(anchor, add)
open(p, "w").write(s)
EOF
echo "$dest/node_modules/.bin/srt"
