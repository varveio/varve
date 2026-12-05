#!/usr/bin/env bash
# Signs the darwin executables of a packages directory (build.sh --packages)
# with the Developer ID certificate, hardened runtime on, and has Apple
# notarize them, in place. quill reads the certificate and the App Store
# Connect key from the environment, waits for Apple's answer and fails on a
# rejection. Both executables go to Apple at once, since each waits minutes
# for its answer. A bare executable cannot carry a stapled ticket: Gatekeeper
# asks Apple on first run.
set -euo pipefail

fail() {
    printf 'codesign: %s\n' "$*" >&2
    exit 1
}

[[ $# -eq 1 ]] || fail "usage: $0 PACKAGES"
packages=$1
quill=${QUILL:-quill}
for name in QUILL_SIGN_P12 QUILL_SIGN_PASSWORD QUILL_NOTARY_KEY QUILL_NOTARY_KEY_ID QUILL_NOTARY_ISSUER; do
    [[ -n ${!name:-} ]] || fail "$name is not set"
done

binaries=("$packages/darwin_amd64/varve" "$packages/darwin_arm64/varve")
for binary in "${binaries[@]}"; do
    [[ -f $binary && ! -L $binary && -s $binary ]] || fail "$binary is missing, empty or a link"
done

logs=$(mktemp -d "${TMPDIR:-/tmp}/varve-codesign.XXXXXXXX")
trap 'rm -rf -- "$logs"' EXIT
pids=()
for index in "${!binaries[@]}"; do
    "$quill" sign-and-notarize "${binaries[index]}" > "$logs/$index" 2>&1 &
    pids+=($!)
done
failed=0
for index in "${!binaries[@]}"; do
    if wait "${pids[index]}"; then
        printf 'signed and notarized %s\n' "${binaries[index]}"
    else
        printf 'signing or notarizing %s failed\n' "${binaries[index]}" >&2
        failed=1
    fi
    cat "$logs/$index"
done
[[ $failed -eq 0 ]] || exit 1
