#!/usr/bin/env bash
# Tests acceptance-systems.sh against pull requests made in a scratch Git
# repository: one commit on top of main for each case.
set -euo pipefail
script=$(cd -- "$(dirname -- "$0")" && pwd)/acceptance-systems.sh
all='["ubuntu-latest", "macos-latest", "windows-latest"]'
linux='["ubuntu-latest"]'
repo=$(mktemp -d)
trap 'rm -rf -- "$repo"' EXIT
cd "$repo"
git init -q -b main
git config user.name test
git config user.email test@example.org
# Objects stay loose, so the test can take one away below.
git config gc.auto 0
git config maintenance.auto false
mkdir -p internal/service internal/cli docs
printf 'package service\n' > internal/service/range.go
printf '//go:build !linux && !windows\n\npackage service\n' > internal/service/socket_other.go
printf 'package service\n\nimport "runtime"\n\nvar windows = runtime.GOOS == "windows"\n' > internal/service/links.go
printf 'package cli\n' > internal/cli/gone.go
printf 'package cli\n\nimport "example.org/storagepath"\n\nvar pipe = storagepath.NativeWindows\n' > internal/cli/help.go
git add -A
git commit -q -m main

for event in push workflow_dispatch; do
    [[ $("$script" "$event") == "$all" ]]
done

# expect SYSTEMS CHANGE...: a pull request that runs CHANGE, a shell command.
expect() {
    local want=$1 change=$2 got
    git checkout -q -B pr main
    eval "$change"
    git add -A
    git commit -q --allow-empty -m pr
    got=$("$script" pull_request main pr)
    [[ $got == "$want" ]] || {
        echo "acceptance-systems: $change gave $got, want $want" >&2
        exit 1
    }
}

expect "$linux" 'mkdir -p docs && echo x > docs/install.md'
expect "$linux" 'echo "// more" >> internal/service/range.go'
expect "$linux" 'mkdir -p internal/cli && echo x > internal/cli/windows.md'
expect "$linux" 'echo x > go.mod.md'
for path in acceptance/scenarios/du.txtar .github/workflows/ci.yml .github/actions/setup-go/action.yml \
    scripts/ci/drive.ps1 go.mod go.sum internal/localfs/walk.go internal/mounts/mounts.go \
    internal/service/refresh_windows.go internal/cli/signal_unix_test.go cmd/varve/main_darwin.go \
    internal/cli/output_windows_amd64.go internal/cli/output_darwin_arm64_test.go; do
    expect "$all" "mkdir -p '$(dirname "$path")' && echo x > '$path'"
done
# Git quotes such a name unless asked not to.
expect "$all" "mkdir -p acceptance/testdata && echo x > 'acceptance/testdata/café.txt'"
# A build constraint or a runtime.GOOS test, in the change or before it.
expect "$all" 'echo "// more" >> internal/service/socket_other.go'
expect "$all" 'echo "// more" >> internal/service/links.go'
expect "$all" 'printf "//go:build windows\n\npackage service\n" > internal/service/range.go'
expect "$all" 'git rm -q internal/service/socket_other.go'
expect "$all" 'echo "// more" >> internal/cli/help.go'
expect "$all" 'printf "package main\n\nimport rt \"runtime\"\n\nvar w = rt.GOOS == \"windows\"\n" > internal/cli/alias.go'
expect "$all" 'printf "    //go:build windows\n\npackage cli\n" > internal/cli/console.go'
expect "$linux" 'git rm -q internal/cli/gone.go'

# A diff that cannot run, or a change that cannot be read, is no answer.
if "$script" pull_request main no-such-branch 2>/dev/null; then exit 1; fi
git checkout -q -B pr main
echo "// more" >> internal/service/socket_other.go
git commit -q -am pr
blob=$(git rev-parse main:internal/service/socket_other.go)
rm -- ".git/objects/${blob:0:2}/${blob:2}"
if "$script" pull_request main pr 2>/dev/null; then
    echo "acceptance-systems: a change that cannot be read passed" >&2
    exit 1
fi
echo "acceptance-systems: ok"
