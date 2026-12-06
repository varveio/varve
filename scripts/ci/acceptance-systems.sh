#!/usr/bin/env bash
# Print, as a JSON array, the runners the acceptance scenarios run on.
#
#   acceptance-systems.sh EVENT [BASE HEAD]
#
# Every event but pull_request gets Linux, macOS and Windows. A pull request
# gets Linux, and macOS and Windows as well when it changes something that
# differs between them: the scenarios or their harness, CI, the dependencies,
# a package that wraps the system, or a Go file that picks systems, before or
# after the change. A Go file picks systems by its name (_windows.go,
# _darwin_arm64_test.go), by a build constraint, or by naming GOOS or
# storagepath.NativeWindows. The changes are the diff from the merge base
# of BASE and HEAD to HEAD. Any failure on the way fails the script instead
# of reading as no change.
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
# Each change is ":MODE MODE OLD NEW STATUS" and its path, NUL after each.
git diff -z --raw --no-abbrev --no-renames "$merge_base" "$head" > "$list"

platform='^(acceptance/|\.github/(workflows|actions)/|scripts/ci/|go\.(mod|sum)$|internal/(localfs|mounts|swathlist|fileuri|winhandle|npipe)/)|_(windows|darwin|linux|unix)(_[a-z0-9]+)?(_test)?\.go$'
absent=0000000000000000000000000000000000000000

# Whether the Go source in blob ID picks systems. An absent side picks none;
# a blob that cannot be read fails the script.
picks() {
    local id=$1 text
    [[ $id != "$absent" ]] || return 1
    text=$(git cat-file blob "$id") || exit 1
    [[ $text =~ (^|$'\n')[[:space:]]*//go:build || $text == *GOOS* || $text == *NativeWindows* ]]
}

# The loop ends at the end of the list or at a read that fails: it must
# have read every field the list holds, two to a change.
fields=$(tr -cd '\0' < "$list" | wc -c)
read_fields=0
while IFS= read -r -d '' change && IFS= read -r -d '' path; do
    read_fields=$((read_fields + 2))
    read -r _ _ old new _ <<< "$change"
    if [[ $path =~ $platform ]] || { [[ $path == *.go ]] && { picks "$old" || picks "$new"; }; }; then
        echo "$all"
        exit 0
    fi
done < "$list"
if (( read_fields != fields )) || [[ -n $(tail -c 1 "$list" | tr -d '\0') ]]; then
    echo "acceptance-systems: the list of changes was not read whole" >&2
    exit 1
fi
echo '["ubuntu-latest"]'
