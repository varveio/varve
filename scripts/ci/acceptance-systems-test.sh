#!/usr/bin/env bash
set -euo pipefail
cd -- "$(dirname -- "$0")"
all='["ubuntu-latest", "macos-latest", "windows-latest"]'
git() {
    [[ $* == "diff --no-renames --name-only base...head" ]] || return 1
    printf '%s\n' "$CHANGED"
}
export -f git

for event in push workflow_dispatch; do
    [[ $(./acceptance-systems.sh "$event") == "$all" ]]
done

export CHANGED
[[ $(CHANGED='docs/guide/install.md' ./acceptance-systems.sh pull_request base head) == '["ubuntu-latest"]' ]]
for path in \
    acceptance/scenarios/du-filesystem.txtar \
    .github/workflows/ci.yml \
    .github/actions/setup-go/action.yml \
    scripts/ci/windows-acceptance-drive.ps1 \
    go.mod \
    go.sum \
    internal/localfs/walk.go \
    internal/mounts/mounts.go \
    internal/service/refresh_windows.go \
    internal/cli/signal_unix_test.go \
    cmd/varve/main_darwin.go; do
    [[ $(CHANGED="$path" ./acceptance-systems.sh pull_request base head) == "$all" ]] || {
        echo "expected every system for $path" >&2
        exit 1
    }
done
for path in internal/service/range_version.go internal/cli/windows.md docs/go.mod.md README.md; do
    [[ $(CHANGED="$path" ./acceptance-systems.sh pull_request base head) == '["ubuntu-latest"]' ]] || {
        echo "expected Linux alone for $path" >&2
        exit 1
    }
done

# A diff that cannot run is no answer.
if ./acceptance-systems.sh pull_request other head 2>/dev/null; then exit 1; fi
echo "acceptance-systems: ok"
