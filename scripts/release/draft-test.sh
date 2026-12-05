#!/usr/bin/env bash
# Exercise draft recovery and publication locally. Every network call is a fixture.
set -euo pipefail
scripts=$(cd -- "$(dirname -- "$0")" && pwd)
export RUNNER_TEMP
RUNNER_TEMP=$(mktemp -d)
trap 'rm -rf -- "$RUNNER_TEMP"' EXIT
export GH_TOKEN=fixture GITHUB_REPOSITORY=example/varve KIND=rc
export GITHUB_REF_NAME=v1.2.0-rc.2 GITHUB_REF=refs/tags/v1.2.0-rc.2
export GITHUB_SHA GIT_DIR GITHUB_OUTPUT="$RUNNER_TEMP/output"
GIT_DIR=$(git rev-parse --absolute-git-dir)
GITHUB_SHA=$(git rev-parse HEAD)
cd "$RUNNER_TEMP"
mkdir dist remote
archives=(varve_{linux,darwin}_{amd64,arm64}.tar.gz varve_windows_{amd64,arm64}.zip)
for name in "${archives[@]}"; do echo "$name" > "dist/$name"; done
(cd dist && sha256sum "${archives[@]}") > dist/SHA256SUMS
echo '[{"id":12,"tag_name":"v1.2.0-rc.1","draft":false,"prerelease":true}]' > releases
echo '[]' > assets

gh() {
    case "$1 $2" in
    "release create")
        [[ $* == *"--draft --generate-notes --verify-tag"* ]] || return 1
        if [[ $KIND == rc ]]; then
            [[ $* == *"--prerelease --notes-start-tag v1.2.0-rc.1" ]] || return 1
        else
            [[ $* == *"--notes-file $RUNNER_TEMP/full-history.md"* && $* != *--prerelease* ]] || return 1
            diff <(git log --format='- %s (%h)' "$GITHUB_SHA") <(tail -n +3 full-history.md) || return 1
        fi
        jq --arg tag "$GITHUB_REF_NAME" --arg kind "$KIND" \
            '. + [{id:42,tag_name:$tag,draft:true,prerelease:($kind == "rc")}]' releases > new
        mv new releases
        ;;
    "api --paginate")
        case $3 in
        */releases\?*) cat releases ;;
        */42/assets\?*) cat assets ;;
        *) return 1 ;;
        esac ;;
    "api repos/example/varve/releases/42") jq '.[] | select(.id == 42)' releases ;;
    "api -H")
        [[ $3 == 'Accept: application/octet-stream' ]] || return 1
        cat "remote/${4##*/}" ;;
    "api --method")
        [[ $3 == PATCH && $4 == repos/example/varve/releases/42 &&
           $* == *"-F draft=false -F prerelease=true -f make_latest=false"* ]] || return 1
        jq 'map(if .id == 42 then .draft = false else . end)' releases > new
        mv new releases ;;
    "attestation verify")
        [[ $* == *"--repo $GITHUB_REPOSITORY --signer-workflow $GITHUB_REPOSITORY/.github/workflows/release.yml --source-ref $GITHUB_REF --source-digest $GITHUB_SHA" ]] || return 1
        echo "$3" >> "$RUNNER_TEMP/verified"
        [[ $3 != "${REJECT_ATTESTATION:-}" ]] ;;
    *) return 1 ;;
    esac
}
curl() {
    local url=${!#} name id digest header
    IFS= read -r header
    [[ $header == "Authorization: Bearer $GH_TOKEN" && $* == *"--header @-"* ]] || return 1
    [[ $url == "https://uploads.github.com/repos/example/varve/releases/42/assets?name="* ]] || return 1
    name=${url##*=}
    [[ $name != "${INTERRUPT_AT:-}" ]] || return 1
    id=$(jq 'length + 1' assets)
    cp "dist/$name" "remote/$id"
    digest=$(sha256sum < "remote/$id" | cut -d' ' -f1)
    jq --arg name "$name" --argjson id "$id" --arg digest "sha256:$digest" \
        '. + [{name:$name,id:$id,state:"uploaded",digest:$digest}]' assets > new
    mv new assets
}
export -f gh curl

reject() {
    if "$@"; then echo "unexpected success: $*" >&2; exit 1; fi
}

# Interrupt after the first asset. A mismatch must stop before any new upload.
export INTERRUPT_AT=varve_darwin_amd64.tar.gz
reject "$scripts/draft.sh" prepare dist stored
[[ $(jq length assets) == 1 ]]
unset INTERRUPT_AT
cp assets partial
jq '.[0].digest = "different"' partial > assets
reject "$scripts/draft.sh" prepare dist stored
[[ $(jq length assets) == 1 ]]
jq '. + [.[0] + {name:"unexpected"}]' partial > assets
reject "$scripts/draft.sh" prepare dist stored
cp partial assets
"$scripts/draft.sh" prepare dist stored
[[ $(jq length releases) == 2 && $(jq length assets) == 7 ]]

"$scripts/assets.sh" stored --attest
[[ $(sort -u verified | wc -l) == 7 ]]
export REJECT_ATTESTATION=SHA256SUMS
reject "$scripts/assets.sh" stored --attest
unset REJECT_ATTESTATION
printf 'broken download' >> remote/1
reject "$scripts/draft.sh" prepare dist changed
cp dist/SHA256SUMS remote/1

id=$(sed -n 's/^id=//p' output)
snapshot=$(sed -n 's/^snapshot=//p' output)
cp assets complete
jq '.[0].id += 7' complete > assets
reject "$scripts/draft.sh" publish "$id" "$snapshot"
cp complete assets
"$scripts/draft.sh" publish "$id" "$snapshot"
jq -e 'any(.[]; .id == 42 and .draft == false and .prerelease)' releases >/dev/null
reject "$scripts/draft.sh" prepare dist another
reject "$scripts/draft.sh" publish "$id" "$snapshot"

# The first final after an RC gets the whole history and stays a final draft.
jq 'map(select(.id != 42))' releases > new
mv new releases
echo '[]' > assets
export KIND=final GITHUB_REF_NAME=v1.2.0
"$scripts/draft.sh" prepare dist final
jq -e 'any(.[]; .id == 42 and .draft and .prerelease == false)' releases >/dev/null
reject "$scripts/draft.sh" publish 42 "$snapshot"
