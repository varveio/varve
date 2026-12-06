#!/usr/bin/env bash
set -euo pipefail
cd -- "$(dirname -- "$0")"
export sha=1234567890123456789012345678901234567890
git() {
    [[ $* == "merge-base --is-ancestor $sha refs/remotes/origin/main" && $ON_MAIN == true ]]
}
gh() {
    local filters="--repo test/varve --workflow ci.yml --branch main --commit $sha"
    if [[ $* == "run list $filters --event $SUCCESSFUL_EVENT --status success --limit 1 --json url --jq .[0].url // empty" ]]; then
        echo "https://example.org/run/1"
    fi
}
export -f git gh
export ON_MAIN=true SUCCESSFUL_EVENT
for SUCCESSFUL_EVENT in workflow_dispatch push; do
    ./main-ci.sh test/varve "$sha"
done
for SUCCESSFUL_EVENT in pull_request none; do
    if ./main-ci.sh test/varve "$sha"; then exit 1; fi
done
if ON_MAIN=false SUCCESSFUL_EVENT=workflow_dispatch ./main-ci.sh test/varve "$sha"; then exit 1; fi
