#!/usr/bin/env bash
set -euo pipefail
cd -- "$(dirname -- "$0")"
for tag in v0.0.0 v12.10.123; do
    [[ $(./tag.sh classify "$tag") == "$(printf 'kind=final\nversion=%s' "$tag")" ]]
done
for tag in v0.0.0-rc.0 v1.20.3-rc.123; do
    [[ $(./tag.sh classify "$tag") == "$(printf 'kind=rc\nversion=%s' "$tag")" ]]
done
for tag in '' other 1.2.3 v1.2 v01.2.3 v1.02.3 v1.2.03 v1.2.3-rc.01 v1.2.3-rc v1.2.3-beta.1 v1.2.3+build; do
    if ./tag.sh classify "$tag" >/dev/null 2>&1; then echo "accepted '$tag'" >&2; exit 1; fi
done

# Two pages in API order. Ignore drafts, unrelated tags and later versions.
pages='[{"tag_name":"v1.10.0-rc.2","draft":false,"prerelease":true},
        {"tag_name":"v9.0.0","draft":false,"prerelease":false},
        {"tag_name":"v1.10.0-rc.12","draft":true,"prerelease":true},
        {"tag_name":"v1.9.9","draft":false,"prerelease":true},
        {"tag_name":"v1.10.0-rc.10","draft":false,"prerelease":false}]
       [{"tag_name":"v1.9.0","draft":false,"prerelease":false},
        {"tag_name":"v1.9.0+other","draft":false,"prerelease":false}]'
check() {
    local got
    got=$(./tag.sh previous "$1" <<< "$pages")
    [[ $got == "$2" ]] || { echo "$1: expected '$2', got '$got'" >&2; exit 1; }
}
check v1.10.0-rc.11 v1.10.0-rc.10
check v1.10.0-rc.10 v1.10.0-rc.2
check v1.10.0 v1.9.0
check v1.9.0 ''
check v0.9.0-rc.1 ''
check v1.11.0-rc.1 v1.10.0-rc.10
pages='[{"tag_name":"v1.0.0-rc.1","draft":false,"prerelease":true}]'
check v1.0.0 ''
pages='[]'
check v1.0.0-rc.1 ''
