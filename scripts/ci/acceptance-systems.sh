#!/usr/bin/env bash
# Print, as a JSON array, the runners the acceptance scenarios run on.
#
#   acceptance-systems.sh EVENT [BASE HEAD]
#
# Every event but pull_request gets Linux, macOS and Windows. A pull request
# gets Linux, and macOS and Windows as well when it changes something that
# differs between them: the scenarios or their harness, CI, the dependencies,
# a Go file built for some systems only, or a package that wraps the system.
# The changes are the diff from the merge base of BASE and HEAD to HEAD; a
# diff that cannot run fails the script instead of reading as no change.
set -euo pipefail
all='["ubuntu-latest", "macos-latest", "windows-latest"]'
event=$1
if [[ $event != pull_request ]]; then
    echo "$all"
    exit 0
fi

base=$2
head=$3
changed=$(git diff --no-renames --name-only "$base...$head")
platform='^(acceptance/|\.github/(workflows|actions)/|scripts/ci/|go\.(mod|sum)$|internal/(localfs|mounts|swathlist|fileuri|winhandle|npipe)/)|_(windows|darwin|linux|unix)(_test)?\.go$'
if grep -Eq "$platform" <<< "$changed"; then
    echo "$all"
else
    echo '["ubuntu-latest"]'
fi
