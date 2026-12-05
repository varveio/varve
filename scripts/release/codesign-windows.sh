#!/usr/bin/env bash
# Signs the Windows executables of a packages directory (build.sh --packages)
# with the company's certificate from Azure Artifact Signing, in place, and
# timestamps them. The certificate lives three days; the timestamp keeps the
# signature valid after it expires. jsign reads the access token from the
# environment, so the token is never on a command line. One jsign run signs
# both executables, fetching the certificate chain once. Each signed
# executable is then checked, without a Windows trust store, for the
# company's certificate and a timestamp.
set -euo pipefail

# The subject of the certificate Azure issues for the company, part for part.
# Each signature must name a certificate with exactly these parts, in any order.
signer='CN=Varve Systems Ltd, O=Varve Systems Ltd, L=Tel Aviv, C=IL'

# subject_parts prints the parts of a subject such as signer, one a line, sorted.
subject_parts() {
    local subject=${1// = /=}
    printf '%s\n' "${subject//, /$'\n'}" | LC_ALL=C sort
}

fail() {
    printf 'codesign: %s\n' "$*" >&2
    exit 1
}

[[ $# -eq 1 ]] || fail "usage: $0 PACKAGES"
packages=$1
# JSIGN is the jsign command; AZURE_SIGNING_TOKEN an access token for
# https://codesigning.azure.net.
for name in JSIGN AZURE_SIGNING_TOKEN AZURE_SIGNING_ENDPOINT AZURE_SIGNING_ACCOUNT AZURE_SIGNING_PROFILE; do
    [[ -n ${!name:-} ]] || fail "$name is not set"
done
# jsign takes the endpoint's host, such as weu.codesigning.azure.net; the
# endpoint may also be given as its URL. The values are secrets, so the
# messages do not repeat them.
endpoint=${AZURE_SIGNING_ENDPOINT#https://}
endpoint=${endpoint%/}
[[ $endpoint =~ ^[A-Za-z0-9-]+\.codesigning\.azure\.net$ ]] || fail "AZURE_SIGNING_ENDPOINT is not an Artifact Signing endpoint"
for name in AZURE_SIGNING_ACCOUNT AZURE_SIGNING_PROFILE; do
    [[ ${!name} =~ ^[A-Za-z0-9-]+$ ]] || fail "$name holds other characters than letters, digits and hyphens"
done
# GitHub masks the secret, the endpoint's URL, but not the host within it.
if [[ ${GITHUB_ACTIONS:-} == true ]]; then
    printf '::add-mask::%s\n' "$endpoint"
fi

binaries=("$packages/windows_amd64/varve.exe" "$packages/windows_arm64/varve.exe")
for binary in "${binaries[@]}"; do
    [[ -f $binary && ! -L $binary && -s $binary ]] || fail "$binary is missing, empty or a link"
done

"$JSIGN" --storetype TRUSTEDSIGNING --keystore "$endpoint" --storepass env:AZURE_SIGNING_TOKEN \
    --alias "$AZURE_SIGNING_ACCOUNT/$AZURE_SIGNING_PROFILE" \
    --tsaurl http://timestamp.acs.microsoft.com/ --tsmode RFC3161 \
    "${binaries[@]}" || fail "jsign failed"

# jsign writes the extracted signature beside the file, so each check works
# on a copy: the packages directory must hold the package's files only.
work=$(mktemp -d "${TMPDIR:-/tmp}/varve-codesign.XXXXXXXX")
trap 'rm -rf -- "$work"' EXIT
for index in "${!binaries[@]}"; do
    binary=${binaries[index]}
    copy="$work/$index.exe"
    cp -- "$binary" "$copy"
    "$JSIGN" extract --format PEM "$copy" > /dev/null || fail "$binary carries no signature"
    openssl pkcs7 -in "$copy.sig.pem" -print_certs -noout > "$work/$index.certs" || fail "$binary: unreadable signature"
    named=no
    while IFS= read -r line; do
        [[ $line == subject=* ]] || continue
        [[ $(subject_parts "${line#subject=}") != "$(subject_parts "$signer")" ]] || named=yes
    done < "$work/$index.certs"
    [[ $named == yes ]] || fail "$binary is not signed with the certificate of $signer"
    # The RFC 3161 timestamp is an unsigned attribute of the signature, under
    # Microsoft's object identifier for it.
    openssl asn1parse -in "$copy.sig.pem" > "$work/$index.asn1" || fail "$binary: unreadable signature"
    grep -Eq ':1\.3\.6\.1\.4\.1\.311\.3\.3\.1$' "$work/$index.asn1" || fail "$binary carries no RFC 3161 timestamp"
    printf 'signed and timestamped %s\n' "$binary"
done
