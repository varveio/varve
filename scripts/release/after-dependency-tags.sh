#!/bin/sh
set -eu

usage() {
    printf 'Usage: %s SWATH_TAG SEEKPARQUET_TAG | --cold-check CLONE_URL COMMIT\n' "$0" >&2
    exit 2
}

case "${1:-}" in
    --cold-check) [ "$#" -eq 3 ] || usage ;;
    v*)
        [ "$#" -eq 2 ] || usage
        case "$2" in v*|go/v*) ;; *) usage ;; esac ;;
    *) usage ;;
esac

work=$(mktemp -d "${TMPDIR:-/tmp}/varve-dependency-tags.XXXXXXXX")
trap 'rm -rf -- "$work"' EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

if [ "$1" = --cold-check ]; then
    # Drop inherited tokens and configuration before running Git, Go or npm.
    proxy=https://proxy.golang.org
    case "$2" in
        https://*)
            host=${2#https://}
            case "${host%%/*}" in ''|*@*) usage ;; esac ;;
        file://*) [ "${GOPROXY:-}" != off ] || proxy=off ;;
        *) usage ;;
    esac
    mkdir "$work/home" "$work/tmp" "$work/go-build" "$work/go-mod" "$work/npm"
    cd "$work"
    env -i PATH="$PATH" HOME="$work/home" TMPDIR="$work/tmp" \
        GOCACHE="$work/go-build" GOMODCACHE="$work/go-mod" GOPROXY="$proxy" \
        GOENV=off GOWORK=off GOFLAGS=-p=4 \
        npm_config_cache="$work/npm" npm_config_registry=https://registry.npmjs.org/ \
        npm_config_globalconfig=/dev/null VARVE_TEST_SECOND_DEVICE_DIR="$work/tmp" \
        GIT_CONFIG_NOSYSTEM=1 GIT_CONFIG_GLOBAL=/dev/null GIT_TERMINAL_PROMPT=0 \
        sh -eu -c '
            git -c credential.helper= clone --no-checkout -- "$1" source
            cd source
            commit=$(git rev-parse --verify --end-of-options "$2^{commit}")
            git checkout --detach "$commit"
            go mod download
            make build
            make check
        ' sh "$2" "$3"
    exit
fi

cd "$(dirname "$0")/../.."
export GOWORK=off CGO_ENABLED=0
export GOMODCACHE="$work/go-mod" GOCACHE="$work/go-build" GOPATH="$work/go"
export HOME="$work/home" XDG_CONFIG_HOME="$work/config"
export TMPDIR="$work/tmp" GOTMPDIR="$work/tmp" npm_config_cache="$work/npm"
export GOFLAGS="${GOFLAGS:+$GOFLAGS }-modcacherw"
mkdir "$HOME" "$XDG_CONFIG_HOME" "$TMPDIR"
swath=github.com/varveio/swath
seekparquet=github.com/varveio/seekparquet/go
go get "$swath@$1" "$seekparquet@${2#go/}"
go mod tidy

# Use the selected module versions and the same targets as the release build.
swath_version=$(go list -m -f '{{.Version}}' "$swath")
seekparquet_version=$(go list -m -f '{{.Version}}' "$seekparquet")
parquet=github.com/parquet-go/parquet-go
parquet_version=$(go list -m -f '{{.Version}}' "$parquet")
hard_links=docs/internals/hard-links.md
sed -e "s|$swath@[^\`]*\`|$swath@$swath_version\`|" \
    -e "s|$seekparquet@[^\`]*\`|$seekparquet@$seekparquet_version\`|" \
    -e "s|$parquet@[^\`]*\`|$parquet@$parquet_version\`|" \
    "$hard_links" > "$work/hard-links.md"
npm ci --prefix ui
make ui
set --
for target in linux/amd64 linux/arm64 darwin/amd64 darwin/arm64 windows/amd64 windows/arm64; do
    binary="$work/${target%/*}-${target#*/}"
    GOOS="${target%/*}" GOARCH="${target#*/}" go build -tags embedui -trimpath -o "$binary" ./cmd/varve
    set -- "$@" "$binary"
done
./scripts/release/notices.sh "$@" -- "$work/THIRD_PARTY_NOTICES" internal/ui/dist/npm-licenses.json
cp "$work/THIRD_PARTY_NOTICES" THIRD_PARTY_NOTICES
cp "$work/hard-links.md" "$hard_links"

git --no-pager diff HEAD -- go.mod go.sum THIRD_PARTY_NOTICES "$hard_links"
