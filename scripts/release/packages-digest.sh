#!/usr/bin/env bash
# Prints one SHA-256 over the names and contents of every file of a packages
# directory (build.sh --packages). A job of the Release workflow publishes it
# and the next compares it with what it downloaded, so the bytes that are
# code-signed and archived are the bytes that were built.
set -euo pipefail

[[ $# -eq 1 && -d $1 ]] || {
    printf 'usage: %s PACKAGES\n' "$0" >&2
    exit 1
}
cd -- "$1"
find . -type f -print0 | LC_ALL=C sort -z | xargs -0 sha256sum | sha256sum | cut -d' ' -f1
