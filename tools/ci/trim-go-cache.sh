#!/usr/bin/env bash
# Removes the Go build-cache entries the job did not use, before the cache is saved (D-627).
# Usage: tools/ci/trim-go-cache.sh <go build cache directory>
#
# Each run restores the previous run's cache and saves it again, so without this the entries of old
# commits pile up (the "rest" shard reached 3.1 GB compressed: 45s to restore, 36s to save). The go
# command refreshes the mtime of an entry it uses when that is over an hour old, so anything older
# than 90 minutes was not used by this job (timeout 10 minutes). Only entries (*-a, *-d) are touched.
set -euo pipefail

dir=${1:?usage: trim-go-cache.sh <dir>}
[[ -d $dir ]] || exit 0
find "$dir" -type f \( -name '*-a' -o -name '*-d' \) -mmin +90 -delete
