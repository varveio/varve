#!/usr/bin/env bash
# Port the two single-file contracts at a PR tip onto the current fragments.
set -euo pipefail
if [[ $# != 1 ]]; then
    echo "usage: internal/contracttool/rebase.sh PR_TIP" >&2
    exit 2
fi
cd "$(git rev-parse --show-toplevel)"
tip=$(git rev-parse --verify --end-of-options "$1^{commit}")
base=$(git merge-base HEAD "$tip")
if ! git diff --quiet "$base" "$tip" -- api/v1/providers/; then
    echo "Warning: this PR changed api/v1/providers/. Carry over its provider edits before running make generate." >&2
fi
scratch=$(mktemp -d)
trap 'rm -rf -- "$scratch"' EXIT
# Use the checkout's layout for both sides of the three-way patch.
go build -o "$scratch/contracttool" ./internal/contracttool
"$scratch/contracttool" split --rev "$base" --out "$scratch/base/api/v1"
"$scratch/contracttool" split --rev "$tip" --out "$scratch/tip/api/v1"
(
    export GIT_INDEX_FILE="$scratch/index"
    git --work-tree="$scratch/base" add -f -- api/v1/cli api/v1/openapi
    before=$(git write-tree)
    git read-tree --empty
    git --work-tree="$scratch/tip" add -f -- api/v1/cli api/v1/openapi
    git diff --cached --full-index --binary "$before" -- api/v1/cli api/v1/openapi
) > "$scratch/fragments.patch"
git apply --3way --allow-empty "$scratch/fragments.patch"
