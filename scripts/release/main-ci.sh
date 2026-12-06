#!/usr/bin/env bash
# Check the commit against the fetched main and the public repository's CI.
set -euo pipefail
repo=$1
sha=$2
[[ $sha =~ ^[0-9a-fA-F]{40}$ ]] || { echo "Expected a full commit SHA" >&2; exit 1; }
git merge-base --is-ancestor "$sha" refs/remotes/origin/main || {
    echo "Commit $sha must be on origin/main" >&2
    exit 1
}
for event in push workflow_dispatch; do
    run=$(gh run list --repo "$repo" --workflow ci.yml --branch main --commit "$sha" \
        --event "$event" --status success --limit 1 --json url --jq '.[0].url // empty')
    if [[ -n $run ]]; then
        printf 'Qualified %s with %s CI on main: %s\n' "$sha" "$event" "$run"
        exit 0
    fi
done
echo "No successful full CI run on main for $sha. Wait for CI or run CI manually on main." >&2
exit 1
