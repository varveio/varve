#!/usr/bin/env bash
# Create/resume a draft and read back its assets, or publish the verified RC.
set -euo pipefail
scripts=$(cd -- "$(dirname -- "$0")" && pwd)
releases="repos/$GITHUB_REPOSITORY/releases"
tag=$GITHUB_REF_NAME

fail() { echo "release: $*" >&2; exit 1; }

# List with the writer's token: GitHub hides drafts from read-only clients.
list() { gh api --paginate "$releases?per_page=100"; }

release_id() {
    jq -ser --arg tag "$tag" '[.[][] | select(.tag_name == $tag) | .id] |
        if length > 1 then error("multiple releases for tag") else .[0] // "" end'
}

check_draft() {
    release=$(gh api "$releases/$id")
    jq -e --arg tag "$tag" --arg kind "$KIND" \
        '.tag_name == $tag and .draft == true and .prerelease == ($kind == "rc")' >/dev/null <<< "$release" ||
        fail "release $id must still be the $KIND draft for $tag (already published or changed)"
}

# Asset IDs distinguish replacement uploads, even under the same filename.
snapshot() {
    gh api --paginate "$releases/$id/assets?per_page=100" |
        jq -cs 'add | map({name, id, state, digest}) | sort_by(.name)'
}

fingerprint() { sha256sum | cut -d' ' -f1; }

case $1 in
prepare)
    src=$2
    stored=$3
    "$scripts/assets.sh" "$src"
    pages=$(list)
    id=$(release_id <<< "$pages")
    if [[ -z $id ]]; then
        previous=$("$scripts/tag.sh" previous "$tag" <<< "$pages")
        flags=(--draft --generate-notes --verify-tag --title "$tag")
        [[ $KIND != rc ]] || flags+=(--prerelease)
        if [[ -n $previous ]]; then
            flags+=(--notes-start-tag "$previous")
        elif jq -se 'any(.[][]; .draft == false)' >/dev/null <<< "$pages"; then
            # With earlier RCs but no stable base, GitHub can choose an RC
            # automatically. Include the full tagged history in the first final.
            notes="$RUNNER_TEMP/full-history.md"
            {
                printf '## Changes through %s\n\n' "$tag"
                git log --format='- %s (%h)' "$GITHUB_SHA"
            } > "$notes"
            flags+=(--notes-file "$notes")
        fi
        gh release create "$tag" --repo "$GITHUB_REPOSITORY" "${flags[@]}"
        # The list can lag the creation: ask again before giving up.
        for _ in 1 2 3 4 5 6; do
            id=$(list | release_id)
            [[ -z $id ]] || break
            sleep "${DRAFT_LIST_WAIT:-5}"
        done
    fi
    [[ $id =~ ^[0-9]+$ ]] || fail "no release ID for $tag"
    check_draft
    assets=$(snapshot)
    # Check *all* existing assets before uploading any missing ones.
    # Accept only names from the locally checked set; never open a remote path.
    files=("$src"/*)
    for file in "${files[@]}"; do
        name=${file##*/}
        digest="sha256:$(fingerprint < "$file")"
        jq -e --arg name "$name" --arg digest "$digest" \
            'all(.[] | select(.name == $name); .state == "uploaded" and .digest == $digest)' \
            >/dev/null <<< "$assets" || fail "$name differs or its upload is incomplete"
    done
    names=$(printf '%s\n' "${files[@]##*/}" | jq -Rsc 'split("\n")[:-1]')
    jq -e --argjson names "$names" '([.[].name] - $names) == []' >/dev/null <<< "$assets" ||
        fail "draft contains an unexpected asset"
    for file in "${files[@]}"; do
        name=${file##*/}
        if ! jq -e --arg name "$name" 'any(.[]; .name == $name)' >/dev/null <<< "$assets"; then
            check_draft
            printf 'Authorization: Bearer %s\n' "$GH_TOKEN" |
                curl --silent --show-error --fail --output /dev/null --header @- \
                    --header 'Content-Type: application/octet-stream' \
                    --data-binary "@$file" "https://uploads.github.com/$releases/$id/assets?name=$name"
        fi
    done
    check_draft
    assets=$(snapshot)
    jq -e --argjson names "$names" 'map(.name) == ($names | sort) and all(.[]; .state == "uploaded")' \
        >/dev/null <<< "$assets" || fail "draft asset set changed"
    mkdir -- "$stored"
    for file in "${files[@]}"; do
        name=${file##*/}
        asset_id=$(jq -er --arg name "$name" '.[] | select(.name == $name) | .id' <<< "$assets")
        gh api -H 'Accept: application/octet-stream' "$releases/assets/$asset_id" > "$stored/$name"
        cmp -- "$file" "$stored/$name" || fail "downloaded $name differs from the build"
    done
    "$scripts/assets.sh" "$stored"
    printf 'id=%s\nsnapshot=%s\n' "$id" "$(fingerprint <<< "$assets")" >> "$GITHUB_OUTPUT"
    ;;
publish)
    id=$2
    [[ $KIND == rc && $id =~ ^[0-9]+$ ]] || fail "expected a verified RC draft ID"
    check_draft
    current=$(snapshot | fingerprint)
    [[ $current == "$3" ]] || fail "draft assets changed after verification"
    case $WINDOWS_SIGNING in
        success) windows=signed ;;
        skipped) windows=unsigned ;;
        *) fail "unexpected Windows signing result: $WINDOWS_SIGNING" ;;
    esac
    [[ -n $SWATH_VERSION ]] || fail "missing Swath build version"
    preface="Varve reports disk and cloud bucket usage and estimates storage costs.

This release candidate was built against Swath $SWATH_VERSION. The Windows executables are $windows.
See the [install guide](https://varve.io/docs/guide/install)."
    # Apply the preface when publishing so a resumed draft keeps its notes.
    payload="$RUNNER_TEMP/publish.json"
    jq --arg title "Varve $tag" --arg preface "$preface" \
        '{name:$title, body:($preface + "\n\n" + .body), draft:false, prerelease:true, make_latest:"false"}' \
        <<< "$release" > "$payload"
    # The commits endpoint peels annotated tags. Qualify the ref to exclude
    # a same-named branch, and read it from GitHub immediately before PATCH.
    commit=$(gh api "repos/$GITHUB_REPOSITORY/commits/refs%2Ftags%2F$tag" --jq .sha)
    [[ $commit == "$GITHUB_SHA" ]] || fail "$tag now points to $commit, built $GITHUB_SHA"
    gh api --method PATCH "$releases/$id" --input "$payload" --jq .html_url
    ;;
*) fail "usage: $0 prepare DIST NEW_DIRECTORY | publish ID SNAPSHOT" ;;
esac
