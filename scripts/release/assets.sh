#!/usr/bin/env bash
# Check the complete archive set and every checksum without trusting paths in
# the manifest. With --attest, verify provenance of the downloaded bytes too.
set -euo pipefail
cd -- "$1"
archives=(varve_{linux,darwin}_{amd64,arm64}.tar.gz varve_windows_{amd64,arm64}.zip)
assets=("${archives[@]}" SHA256SUMS)
shopt -s nullglob dotglob
found=(*)
[[ ${#found[@]} == ${#assets[@]} ]] || { echo "Expected exactly seven release assets" >&2; exit 1; }
for name in "${assets[@]}"; do
    [[ -f $name && -s $name && ! -L $name ]] || { echo "Invalid asset: $name" >&2; exit 1; }
done
# build.sh writes the six entries in platform order.
sha256sum "${archives[@]}" | diff -u SHA256SUMS -
if [[ ${2:-} == --attest ]]; then
    for name in "${assets[@]}"; do
        gh attestation verify "$name" --repo "$GITHUB_REPOSITORY" \
            --signer-workflow "$GITHUB_REPOSITORY/.github/workflows/release.yml" \
            --source-ref "$GITHUB_REF" --source-digest "$GITHUB_SHA"
    done
fi
