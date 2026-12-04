#!/usr/bin/env bash
set -euo pipefail

fail() {
    printf 'release: %s\n' "$*" >&2
    exit 1
}

# require_file fails the build, naming the file, if it is missing or empty.
require_file() {
    [[ -f $1 && -s $1 ]] || fail "$1 is missing or empty"
}

[[ $# -le 1 ]] || fail "usage: $0 [commit]"
root=$(git -C "$(dirname "${BASH_SOURCE[0]}")" rev-parse --show-toplevel)
revision=$(git -C "$root" rev-parse --verify --end-of-options "${1:-HEAD}^{commit}")
output="$root/dist"
[[ ! -e $output && ! -L $output ]] || fail "move or remove $output before building"

work=$(mktemp -d "${TMPDIR:-/tmp}/varve-release.XXXXXXXX")
trap 'rm -rf -- "$work"' EXIT
trap 'exit 130' INT
trap 'exit 143' TERM
git clone --no-local --no-checkout -- "$root" "$work/source"
cd "$work/source"
if ! git cat-file -e "$revision^{commit}"; then
    git fetch --no-tags origin "$revision"
fi
git checkout --detach "$revision"

# Every archive carries these beside the executable and its generated notices.
documents=(LICENSE README.md)
if [[ -e NOTICE || -L NOTICE ]]; then
    documents+=(NOTICE)
fi
for document in "${documents[@]}"; do
    require_file "$document"
done

# Match the Makefile's stamps, using only the detached checkout.
version=$(git describe --tags --match 'v*' --exact-match HEAD 2>/dev/null || echo 0.1.0-dev)
commit=$(git rev-parse --short HEAD)
date=$(git log -1 --format=%cI)
archive_epoch=$(git log -1 --format=%ct)
archive_touch_time=$(TZ=UTC git -c log.date=format-local:%Y%m%d%H%M.%S log -1 --format=%cd)
ldflags="-s -w -X main.version=$version -X main.commit=$commit -X main.buildDate=$date"

export CGO_ENABLED=0 GOTOOLCHAIN=go1.27.4 GOWORK=off GOFLAGS=
host="$(go env GOHOSTOS)/$(go env GOHOSTARCH)"
npm ci --no-audit --prefix ui >&2
npm run build --prefix ui >&2

# The embedded bundle and this license report come from the same build.
report=internal/ui/dist/npm-licenses.json
require_file "$report"

mkdir "$work/archives" "$work/package"
names=()
executables=()
for platform in linux/amd64 linux/arm64 darwin/amd64 darwin/arm64 windows/amd64 windows/arm64; do
    os=${platform%/*}
    arch=${platform#*/}
    executable=varve
    if [[ $os == windows ]]; then
        executable=varve.exe
    fi

    printf 'Building %s\n' "$platform" >&2
    name="${os}_${arch}"
    package="$work/package/$name"
    mkdir "$package"
    binary="$package/$executable"
    GOOS="$os" GOARCH="$arch" go build -tags embedui -trimpath -ldflags "$ldflags" -o "$binary" ./cmd/varve

    # Check the actual index and its entry script, even for cross-built binaries.
    node - "$binary" <<'JS'
const { readFileSync } = require("node:fs");
const binary = readFileSync(process.argv[2]);
const dist = "internal/ui/dist";
const index = readFileSync(dist + "/index.html");
const entry = index.toString().match(/<script\b[^>]*\bsrc="(\/assets\/[^"]+\.js)"/)?.[1];
if (!entry || !binary.includes(index) || !binary.includes(readFileSync(dist + entry))) {
    throw new Error("binary is missing the built UI index or entry script");
}
JS

    if [[ $platform == "$host" ]]; then
        actual=$("$binary" version -o json)
        node - "$actual" "$version" "$commit" "$date" <<'JS' || fail "unexpected version stamps in $platform: $actual"
const [actual, version, commit, date] = process.argv.slice(2);
const stamps = JSON.parse(actual);
// Git gives whole seconds with an offset. The CLI writes UTC with nine fractional digits.
const builtAt = new Date(date).toISOString().replace(".000Z", ".000000000Z");
if (stamps.version !== version || stamps.commit !== commit || stamps.built_at !== builtAt) {
    process.exitCode = 1;
}
JS
    fi

    ./scripts/release/notices.sh "$binary" "$package/THIRD_PARTY_NOTICES" "$report"
    cp -- "${documents[@]}" "$package/"
    require_file "$package/THIRD_PARTY_NOTICES"

    names+=("$name")
    executables+=("$executable")
done

# Every package is complete before any archive is written.
# Use the host Go toolchain to write ZIPs without requiring a zip utility.
cat > "$work/zip.go" <<'GO'
package main

import (
	"archive/zip"
	"log"
	"os"
)

func main() {
	archive, err := os.Create(os.Args[1])
	if err != nil {
		log.Fatal(err)
	}
	writer := zip.NewWriter(archive)
	if err := writer.AddFS(os.DirFS(os.Args[2])); err != nil {
		log.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		log.Fatal(err)
	}
	if err := archive.Close(); err != nil {
		log.Fatal(err)
	}
}
GO

archives=()
for index in "${!names[@]}"; do
    package="$work/package/${names[index]}"
    members=("${executables[index]}" "${documents[@]}" THIRD_PARTY_NOTICES)
    if [[ ${names[index]} == windows_* ]]; then
        archive="varve_${names[index]}.zip"
        # AddFS walks in lexical order and preserves each staged file's mtime.
        (cd "$package" && TZ=UTC touch -t "$archive_touch_time" "${members[@]}")
        GOOS="${host%/*}" GOARCH="${host#*/}" go run "$work/zip.go" "$work/archives/$archive" "$package"
    else
        archive="varve_${names[index]}.tar.gz"
        # Sort explicit member names, which tar's --sort only does for directory walks.
        printf '%s\n' "${members[@]}" | LC_ALL=C sort |
            tar --owner=0 --group=0 --numeric-owner --mtime="@$archive_epoch" --sort=name \
                -cf - -C "$package" -T - |
            gzip -n -9 > "$work/archives/$archive"
    fi
    archives+=("$archive")
done

(
    cd "$work/archives"
    if command -v sha256sum >/dev/null; then
        sha256sum "${archives[@]}" > SHA256SUMS
    else
        shasum -a 256 "${archives[@]}" > SHA256SUMS
    fi
)

mkdir -- "$output"
mv -- "$work/archives/"* "$output/"
printf '%s\n' "$output"
