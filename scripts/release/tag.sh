#!/usr/bin/env bash
# Classify a release tag, or select its notes base from REST release-list pages.
set -euo pipefail
export LC_ALL=C

number='(0|[1-9][0-9]*)'
tag_pattern="^v${number}\\.${number}\\.${number}(-rc\\.${number})?$"
[[ $# == 2 && $2 =~ $tag_pattern ]] || {
    echo "Expected vX.Y.Z or vX.Y.Z-rc.N with numeric components and no leading zeros." >&2
    exit 1
}
tag=$2
kind=final
[[ $tag != *-rc.* ]] || kind=rc

# GNU version sort compares digit runs without converting them to machine integers.
# At one base version every candidate sorts before the corresponding final.
rank() {
    local tag=$1
    if [[ $tag == *-rc.* ]]; then
        printf '%s.0.%s %s\n' "${tag%-rc.*}" "${tag##*-rc.}" "$tag"
    else
        printf '%s.1.0 %s\n' "$tag" "$tag"
    fi
}

case $1 in
classify)
    printf 'kind=%s\nversion=%s\n' "$kind" "$tag"
    ;;
previous)
    {
        rank "$tag"
        jq -r --arg kind "$kind" '.[] | select(.draft == false and ($kind == "rc" or .prerelease == false)) | .tag_name' |
        while IFS= read -r other; do
            [[ $other =~ $tag_pattern && $other != "$tag" ]] || continue
            [[ $kind == rc || $other != *-rc.* ]] || continue
            rank "$other"
        done
    } | sort -k1,1V | awk -v target="$tag" '$2 == target {print previous} {previous=$2}'
    ;;
*) echo "usage: $0 classify|previous TAG" >&2; exit 2 ;;
esac
