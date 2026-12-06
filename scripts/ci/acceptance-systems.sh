#!/usr/bin/env bash
# Print, as a JSON array, the runners the acceptance scenarios run on.
#
#   acceptance-systems.sh EVENT [BASE HEAD]
#
# Every event but pull_request gets Linux, macOS and Windows. A pull request
# gets Linux, and macOS and Windows as well when it changes something that
# differs between them: the scenarios or their harness, CI, the dependencies,
# a package that wraps the system, or a Go file whose name, build constraint
# or runtime.GOOS test picks systems, before or after the change. The changes
# are the diff from the merge base of BASE and HEAD to HEAD. Any failure on
# the way fails the script instead of reading as no change.
set -euo pipefail
all='["ubuntu-latest", "macos-latest", "windows-latest"]'
event=$1
if [[ $event != pull_request ]]; then
    echo "$all"
    exit 0
fi

base=$(git rev-parse --verify "$2^{commit}")
head=$(git rev-parse --verify "$3^{commit}")
merge_base=$(git merge-base "$base" "$head")
list=$(mktemp)
trap 'rm -f -- "$list"' EXIT
git diff -z --no-renames --name-only "$merge_base" "$head" > "$list"

platform='^(acceptance/|\.github/(workflows|actions)/|scripts/ci/|go\.(mod|sum)$|internal/(localfs|mounts|swathlist|fileuri|winhandle|npipe)/)|_(windows|darwin|linux|unix)(_test)?\.go$'

# Whether a Go file at REV picks systems. A file absent at REV picks none.
picks() {
    local rev=$1 path=$2 text
    git cat-file -e "$rev:$path" 2>/dev/null || return 1
    text=$(git show "$rev:$path") || exit 1
    [[ $text =~ (^|$'\n')//go:build || $text == *runtime.GOOS* ]]
}

while IFS= read -r -d '' path; do
    if [[ $path =~ $platform ]]; then
        echo "$all"
        exit 0
    fi
    if [[ $path == *.go ]] && { picks "$merge_base" "$path" || picks "$head" "$path"; }; then
        echo "$all"
        exit 0
    fi
done < "$list"
echo '["ubuntu-latest"]'
